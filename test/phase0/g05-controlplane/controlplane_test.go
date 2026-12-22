package g05controlplane

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

const complexSamplePolicyHuJSON = `{
  // Top-level policy comment preserved across DERP updates
  "acls": [
    // Allow internal ops traffic
    {"action": "accept", "src": ["group:ops"], "dst": ["tag:observer-server:8080"]}, // inline ACL comment
  ],
  /* Multi-line block comment
     protecting grants & posture rules */
  "grants": [
    {
      "src": ["tag:observer-agent"],
      "dst": ["tag:observer-server"],
      "ip": ["tcp:8080", "tcp:443"],
    },
  ],
  "groups": {
    "group:ops": ["ops@example.com"],
  },
  "tagOwners": {
    "tag:observer-server": ["group:ops"],
    "tag:observer-agent": ["group:ops"],
  },
  "nodeAttrs": [
    {"target": ["tag:observer-server"], "attr": ["funnel:false"]},
  ],
  "tests": [
    {"src": "tag:observer-agent", "accept": ["tag:observer-server:8080"]},
  ],
  // Tailscale DERP customization block
  "derpMap": {
    "omitDefaultRegions": false, // keep official Tailscale fallback relays
    "regions": {
      // Unmanaged custom region 900 must remain untouched
      "900": {
        "RegionID": 900,
        "RegionCode": "unmanaged",
        "RegionName": "Unmanaged Existing Relay",
        "Nodes": [
          {
            "Name": "900a",
            "RegionID": 900,
            "HostName": "derp900.example.com",
            "IPv4": "192.0.2.90",
            "STUNPort": 3478,
            "DERPPort": 443,
          },
        ],
      }, // end of unmanaged 900
    },
  },
}
`

func validRegion901() ManagedDERPRegion {
	return ManagedDERPRegion{
		RegionID:   901,
		RegionCode: "obs-tyo",
		RegionName: "Observer Tokyo Relay",
		Avoid:      false,
		Nodes: []ManagedDERPNode{
			{
				Name:     "901a",
				RegionID: 901,
				HostName: "derp901.example.com",
				IPv4:     "192.0.2.91",
				IPv6:     "2001:db8::91",
				STUNPort: 3478,
				DERPPort: 443,
			},
		},
	}
}

func TestManagedDERPNode_NoInsecureForTestsField(t *testing.T) {
	typ := reflect.TypeOf(ManagedDERPNode{})
	if _, exists := typ.FieldByName("InsecureForTests"); exists {
		t.Fatalf("ManagedDERPNode must NOT expose InsecureForTests")
	}
}

func TestValidateManagedDERPRegion_Table(t *testing.T) {
	tests := []struct {
		name    string
		modify  func(r *ManagedDERPRegion)
		wantErr error
	}{
		{
			name:   "valid_900_boundary",
			modify: func(r *ManagedDERPRegion) { r.RegionID = 900; r.Nodes[0].RegionID = 900 },
		},
		{
			name: "valid_950_custom_ports",
			modify: func(r *ManagedDERPRegion) {
				r.RegionID = 950
				r.Nodes[0].RegionID = 950
				r.Nodes[0].DERPPort = 8443
				r.Nodes[0].STUNPort = 3479
			},
		},
		{
			name:   "valid_999_boundary",
			modify: func(r *ManagedDERPRegion) { r.RegionID = 999; r.Nodes[0].RegionID = 999 },
		},
		{
			name:    "reject_region_id_below_900",
			modify:  func(r *ManagedDERPRegion) { r.RegionID = 899; r.Nodes[0].RegionID = 899 },
			wantErr: ErrInvalidRegionID,
		},
		{
			name:    "reject_region_id_zero",
			modify:  func(r *ManagedDERPRegion) { r.RegionID = 0; r.Nodes[0].RegionID = 0 },
			wantErr: ErrInvalidRegionID,
		},
		{
			name:    "reject_region_id_above_999",
			modify:  func(r *ManagedDERPRegion) { r.RegionID = 1000; r.Nodes[0].RegionID = 1000 },
			wantErr: ErrInvalidRegionID,
		},
		{
			name:    "reject_bare_ipv4_hostname",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].HostName = "192.0.2.91" },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_bare_ipv6_hostname",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].HostName = "2001:db8::91" },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_bracketed_ipv6_hostname",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].HostName = "[2001:db8::91]" },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_empty_hostname",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].HostName = "" },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_hostname_with_scheme",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].HostName = "https://derp901.example.com" },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_hostname_with_port",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].HostName = "derp901.example.com:443" },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_single_label_hostname",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].HostName = "localhost" },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_derp_port_zero",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].DERPPort = 0 },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_derp_port_overflow",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].DERPPort = 65536 },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_stun_port_zero",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].STUNPort = 0 },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_stun_port_negative",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].STUNPort = -1 },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_node_region_mismatch",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].RegionID = 902 },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_empty_nodes",
			modify:  func(r *ManagedDERPRegion) { r.Nodes = nil },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_invalid_ipv4_field",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].IPv4 = "2001:db8::91" },
			wantErr: ErrInvalidDERPConfig,
		},
		{
			name:    "reject_invalid_ipv6_field",
			modify:  func(r *ManagedDERPRegion) { r.Nodes[0].IPv6 = "192.0.2.91" },
			wantErr: ErrInvalidDERPConfig,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			region := validRegion901()
			tc.modify(&region)
			err := ValidateManagedDERPRegion(region)
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected validation error: %v", err)
				}
				return
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("got error %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestPatchAndRemoveManagedDERPRegion_PreservesCommentsAndUnmanaged(t *testing.T) {
	base := []byte(complexSamplePolicyHuJSON)
	reg901 := validRegion901()

	// 1. Insert region 901 alongside unmanaged 900.
	added, err := PatchManagedDERPRegion(base, reg901)
	if err != nil {
		t.Fatalf("PatchManagedDERPRegion(insert) failed: %v", err)
	}
	if err := VerifyUnmanagedPreserved(base, added, 901); err != nil {
		t.Fatalf("VerifyUnmanagedPreserved(base, added) failed: %v", err)
	}

	mustContain := []string{
		"// Top-level policy comment preserved across DERP updates",
		"// Allow internal ops traffic",
		"// inline ACL comment",
		"Multi-line block comment",
		"// Tailscale DERP customization block",
		"// keep official Tailscale fallback relays",
		"// Unmanaged custom region 900 must remain untouched",
		"// end of unmanaged 900",
		`"omitDefaultRegions": false, // keep official Tailscale fallback relays`,
		`{"action": "accept", "src": ["group:ops"], "dst": ["tag:observer-server:8080"]}, // inline ACL comment`,
		`"ip": ["tcp:8080", "tcp:443"],`,
		`"group:ops": ["ops@example.com"],`,
		`"tag:observer-agent": ["group:ops"],`,
		`{"target": ["tag:observer-server"], "attr": ["funnel:false"]},`,
		`{"src": "tag:observer-agent", "accept": ["tag:observer-server:8080"]},`,
		`"DERPPort": 443,`,
		`"derp900.example.com"`,
		`"derp901.example.com"`,
		`"tagOwners"`,
		`"nodeAttrs"`,
		`"tests"`,
		`"grants"`,
		`"groups"`,
	}
	for _, needle := range mustContain {
		if !strings.Contains(string(added), needle) {
			t.Fatalf("added HuJSON missing expected content %q\n---\n%s", needle, string(added))
		}
	}

	// 2. Update region 901 with custom ports and Avoid=true.
	updatedReg := reg901
	updatedReg.Avoid = true
	updatedReg.Nodes[0].DERPPort = 8443
	updatedReg.Nodes[0].STUNPort = 3479

	updated, err := PatchManagedDERPRegion(added, updatedReg)
	if err != nil {
		t.Fatalf("PatchManagedDERPRegion(update) failed: %v", err)
	}
	if err := VerifyUnmanagedPreserved(added, updated, 901); err != nil {
		t.Fatalf("VerifyUnmanagedPreserved(added, updated) failed: %v", err)
	}
	if !strings.Contains(string(updated), `"DERPPort": 8443`) || !strings.Contains(string(updated), `"Avoid": true`) {
		t.Fatalf("updated HuJSON missing updated 901 fields:\n%s", string(updated))
	}

	// 3. Remove region 901 and verify everything unmanaged & all comments remain intact.
	removed, err := RemoveManagedDERPRegion(updated, 901)
	if err != nil {
		t.Fatalf("RemoveManagedDERPRegion failed: %v", err)
	}
	if err := VerifyUnmanagedPreserved(updated, removed, 901); err != nil {
		t.Fatalf("VerifyUnmanagedPreserved(updated, removed) failed: %v", err)
	}
	if err := VerifyUnmanagedPreserved(base, removed, 901); err != nil {
		t.Fatalf("VerifyUnmanagedPreserved(base, removed) failed: %v", err)
	}
	if strings.Contains(string(removed), `"901"`) {
		t.Fatalf("removed HuJSON still contains region 901:\n%s", string(removed))
	}
	if !strings.Contains(string(removed), "// end of unmanaged 900") {
		t.Fatalf("removed HuJSON lost unmanaged region 900 trailing comment:\n%s", string(removed))
	}
}

func TestPatchManagedDERPRegion_CreatesMissingDerpMapOrRegions(t *testing.T) {
	t.Run("creates_derpMap_when_absent", func(t *testing.T) {
		before := []byte("{\n  // Only ACLs present\n  \"acls\": [\n    {\"action\": \"accept\", \"src\": [\"*\"], \"dst\": [\"*:*\"]},\n  ],\n}\n")
		after, err := PatchManagedDERPRegion(before, validRegion901())
		if err != nil {
			t.Fatalf("PatchManagedDERPRegion failed: %v", err)
		}
		if err := VerifyUnmanagedPreserved(before, after, 901); err != nil {
			t.Fatalf("VerifyUnmanagedPreserved failed: %v", err)
		}
		if !strings.Contains(string(after), "// Only ACLs present") || !strings.Contains(string(after), `"901"`) {
			t.Fatalf("unexpected patched output:\n%s", string(after))
		}
	})

	t.Run("creates_regions_inside_existing_derpMap", func(t *testing.T) {
		before := []byte("{\n  \"acls\": [],\n  \"derpMap\": {\n    // Keep omitDefaultRegions false\n    \"omitDefaultRegions\": false,\n  },\n}\n")
		after, err := PatchManagedDERPRegion(before, validRegion901())
		if err != nil {
			t.Fatalf("PatchManagedDERPRegion failed: %v", err)
		}
		if err := VerifyUnmanagedPreserved(before, after, 901); err != nil {
			t.Fatalf("VerifyUnmanagedPreserved failed: %v", err)
		}
		if !strings.Contains(string(after), "// Keep omitDefaultRegions false") || !strings.Contains(string(after), `"omitDefaultRegions": false`) {
			t.Fatalf("unexpected patched output:\n%s", string(after))
		}
	})
}

func TestRemoveManagedDERPRegion_PrecedingManagedPreservesFollowingUnmanagedComment(t *testing.T) {
	before := []byte(`{
  "derpMap": {
    "regions": {
      // managed 901 comment

      "901": {
        "RegionID": 901,
        "RegionCode": "obs",
        "RegionName": "Observer",
        "Nodes": [{"Name": "901a", "RegionID": 901, "HostName": "derp901.example.com", "STUNPort": 3478, "DERPPort": 443}],
      }, // trailing 901 comment
      // Unmanaged 900 leading comment
      "900": {
        "RegionID": 900,
        "RegionCode": "keep",
        "RegionName": "Keep 900",
        "Nodes": [{"Name": "900a", "RegionID": 900, "HostName": "derp900.example.com", "STUNPort": 3478, "DERPPort": 443}],
      },
    },
  },
}
`)
	after, err := RemoveManagedDERPRegion(before, 901)
	if err != nil {
		t.Fatalf("RemoveManagedDERPRegion failed: %v", err)
	}
	if !strings.Contains(string(after), "// Unmanaged 900 leading comment") {
		t.Fatalf("following unmanaged region comment was lost:\n%s", string(after))
	}
}

func TestVerifyUnmanagedPreserved_CatchesTampering(t *testing.T) {
	base := []byte(complexSamplePolicyHuJSON)
	validAfter, err := PatchManagedDERPRegion(base, validRegion901())
	if err != nil {
		t.Fatalf("setup patch failed: %v", err)
	}

	tests := []struct {
		name   string
		tamper func(s string) string
	}{
		{
			name: "tampered_acl_port",
			tamper: func(s string) string {
				return strings.Replace(s, `"tag:observer-server:8080"`, `"tag:observer-server:9999"`, 1)
			},
		},
		{
			name: "tampered_omitDefaultRegions",
			tamper: func(s string) string {
				return strings.Replace(s, `"omitDefaultRegions": false`, `"omitDefaultRegions": true`, 1)
			},
		},
		{
			name: "tampered_unmanaged_region_900",
			tamper: func(s string) string {
				return strings.Replace(s, `"derp900.example.com"`, `"hijacked900.example.com"`, 1)
			},
		},
		{
			name: "deleted_acl_line_comment",
			tamper: func(s string) string {
				return strings.Replace(s, "// inline ACL comment", "", 1)
			},
		},
		{
			name: "deleted_block_comment",
			tamper: func(s string) string {
				return strings.Replace(s, "/* Multi-line block comment\n     protecting grants & posture rules */", "", 1)
			},
		},
		{
			name: "modified_unmanaged_region_comment",
			tamper: func(s string) string {
				return strings.Replace(s, "// end of unmanaged 900", "// altered comment", 1)
			},
		},
		{
			name: "injected_unexpected_comment_outside_managed_entry",
			tamper: func(s string) string {
				return strings.Replace(s, `"tagOwners": {`, "// sneaky injected comment\n  \"tagOwners\": {", 1)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tampered := []byte(tc.tamper(string(validAfter)))
			if bytes.Equal(tampered, validAfter) {
				t.Fatalf("test setup failure: tamper produced identical bytes")
			}
			err := VerifyUnmanagedPreserved(base, tampered, 901)
			if !errors.Is(err, ErrUnmanagedPolicyModified) {
				t.Fatalf("expected ErrUnmanagedPolicyModified, got %v", err)
			}
		})
	}
}

func TestPutPolicyHuJSONIfMatch_RejectsMissingETagBeforeHTTP(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	client, err := NewTailscalePolicyClient(srv.URL, "example.com", "tskey-api-test-REDACTED", srv.Client())
	if err != nil {
		t.Fatalf("NewTailscalePolicyClient failed: %v", err)
	}

	for _, badETag := range []string{"", "   ", "\t\n"} {
		_, err := client.PutPolicyHuJSONIfMatch(context.Background(), []byte(complexSamplePolicyHuJSON), badETag)
		if !errors.Is(err, ErrMissingETag) {
			t.Fatalf("etag %q: got err %v, want ErrMissingETag", badETag, err)
		}
	}
	if got := hits.Load(); got != 0 {
		t.Fatalf("expected 0 HTTP requests for missing ETag, got %d", got)
	}
}

type mockControlPlaneServer struct {
	mu           sync.Mutex
	policy       []byte
	etag         string
	warnings     []string
	directHuJSON bool
	getCount     atomic.Int32
	postCount    atomic.Int32
	lastAccept   string
	lastIfMatch  string
	lastCT       string
	lastQuery    string
}

func (m *mockControlPlaneServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/tailnet/example.com/acl":
			m.getCount.Add(1)
			m.mu.Lock()
			m.lastAccept = r.Header.Get("Accept")
			m.lastQuery = r.URL.RawQuery
			policyCopy := append([]byte(nil), m.policy...)
			etag := m.etag
			warnings := append([]string(nil), m.warnings...)
			direct := m.directHuJSON
			m.mu.Unlock()

			w.Header().Set("ETag", etag)
			if direct {
				w.Header().Set("Content-Type", "application/hujson")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(policyCopy)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			resp := map[string]any{
				"acl":      base64.StdEncoding.EncodeToString(policyCopy),
				"warnings": warnings,
			}
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(resp)

		case r.Method == http.MethodPost && r.URL.Path == "/api/v2/tailnet/example.com/acl":
			m.postCount.Add(1)
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}

			m.mu.Lock()
			defer m.mu.Unlock()
			m.lastAccept = r.Header.Get("Accept")
			m.lastCT = r.Header.Get("Content-Type")
			m.lastIfMatch = r.Header.Get("If-Match")

			if m.lastIfMatch == "" || m.lastIfMatch != m.etag {
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = w.Write([]byte(`{"message":"ACL changed on server (ETag mismatch)"}`))
				return
			}

			m.policy = body
			m.etag = fmt.Sprintf(`"etag-next-%d"`, m.postCount.Load())
			w.Header().Set("ETag", m.etag)
			w.Header().Set("Content-Type", "application/hujson")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v2/tailnet/example.com/devices":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"devices":[{"id":"1001","nodeId":"n12345","name":"node1.example.com","hostname":"node1","addresses":["100.64.0.10"]}]}`))

		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
}

func TestTailscalePolicyClient_ProtocolAnd412Conflict(t *testing.T) {
	t.Run("wrapped_acl_json_and_412_no_retry", func(t *testing.T) {
		mock := &mockControlPlaneServer{
			policy:   []byte(complexSamplePolicyHuJSON),
			etag:     `"etag-v1"`,
			warnings: []string{"group:ops has 1 member"},
		}
		srv := httptest.NewTLSServer(mock.handler())
		defer srv.Close()

		client, err := NewTailscalePolicyClient(srv.URL, "example.com", "tskey-api-test-REDACTED", srv.Client())
		if err != nil {
			t.Fatalf("NewTailscalePolicyClient failed: %v", err)
		}

		raw, etag, warnings, err := client.GetPolicyHuJSON(context.Background())
		if err != nil {
			t.Fatalf("GetPolicyHuJSON failed: %v", err)
		}
		if etag != `"etag-v1"` {
			t.Fatalf("got etag %q, want %q", etag, `"etag-v1"`)
		}
		if len(warnings) != 1 || warnings[0] != "group:ops has 1 member" {
			t.Fatalf("unexpected warnings: %v", warnings)
		}
		if mock.lastQuery != "details=1" || mock.lastAccept != "application/hujson" {
			t.Fatalf("unexpected request metadata query=%q accept=%q", mock.lastQuery, mock.lastAccept)
		}

		patched, err := PatchManagedDERPRegion(raw, validRegion901())
		if err != nil {
			t.Fatalf("PatchManagedDERPRegion failed: %v", err)
		}

		// Simulate concurrent edit changing ETag on server before POST.
		mock.mu.Lock()
		mock.etag = `"etag-v2-concurrent"`
		mock.mu.Unlock()

		_, err = client.PutPolicyHuJSONIfMatch(context.Background(), patched, etag)
		if !errors.Is(err, ErrPolicyConflict) {
			t.Fatalf("expected ErrPolicyConflict on HTTP 412, got %v", err)
		}
		if got := mock.postCount.Load(); got != 1 {
			t.Fatalf("expected exactly 1 POST attempt (zero silent retry), got %d", got)
		}
		if mock.lastCT != "application/hujson" || mock.lastAccept != "application/hujson" || mock.lastIfMatch != `"etag-v1"` {
			t.Fatalf("unexpected POST headers ct=%q accept=%q if-match=%q", mock.lastCT, mock.lastAccept, mock.lastIfMatch)
		}

		// Server policy must remain untouched after 412 abort.
		mock.mu.Lock()
		stillOriginal := bytes.Equal(mock.policy, []byte(complexSamplePolicyHuJSON))
		mock.mu.Unlock()
		if !stillOriginal {
			t.Fatalf("server policy was overwritten despite 412 conflict")
		}
	})

	t.Run("direct_application_hujson_response_and_successful_put", func(t *testing.T) {
		mock := &mockControlPlaneServer{
			policy:       []byte(complexSamplePolicyHuJSON),
			etag:         `"etag-direct-1"`,
			directHuJSON: true,
		}
		srv := httptest.NewServer(mock.handler())
		defer srv.Close()

		client, err := NewTailscalePolicyClient(srv.URL, "example.com", "tskey-api-test-REDACTED", srv.Client())
		if err != nil {
			t.Fatalf("NewTailscalePolicyClient failed: %v", err)
		}

		raw, etag, _, err := client.GetPolicyHuJSON(context.Background())
		if err != nil {
			t.Fatalf("GetPolicyHuJSON failed: %v", err)
		}
		patched, err := PatchManagedDERPRegion(raw, validRegion901())
		if err != nil {
			t.Fatalf("PatchManagedDERPRegion failed: %v", err)
		}

		newETag, err := client.PutPolicyHuJSONIfMatch(context.Background(), patched, etag)
		if err != nil {
			t.Fatalf("PutPolicyHuJSONIfMatch failed: %v", err)
		}
		if newETag != `"etag-next-1"` {
			t.Fatalf("got newETag %q, want %q", newETag, `"etag-next-1"`)
		}
	})

	t.Run("rejects_non_loopback_plain_http", func(t *testing.T) {
		_, err := NewTailscalePolicyClient("http://api.tailscale.com", "example.com", "tskey-api-test-REDACTED", nil)
		if !errors.Is(err, ErrInsecureTransport) {
			t.Fatalf("expected ErrInsecureTransport, got %v", err)
		}
	})
}

func TestRollbackManagedDERP(t *testing.T) {
	t.Run("rollback_removes_newly_added_region_with_fresh_etag", func(t *testing.T) {
		with901, err := PatchManagedDERPRegion([]byte(complexSamplePolicyHuJSON), validRegion901())
		if err != nil {
			t.Fatalf("setup failed: %v", err)
		}
		mock := &mockControlPlaneServer{
			policy: with901,
			etag:   `"etag-live-901"`,
		}
		srv := httptest.NewServer(mock.handler())
		defer srv.Close()

		client, err := NewTailscalePolicyClient(srv.URL, "example.com", "tskey-api-test-REDACTED", srv.Client())
		if err != nil {
			t.Fatalf("NewTailscalePolicyClient failed: %v", err)
		}

		newETag, err := client.RollbackManagedDERP(context.Background(), 901, nil)
		if err != nil {
			t.Fatalf("RollbackManagedDERP(remove) failed: %v", err)
		}
		if newETag == "" || mock.lastIfMatch != `"etag-live-901"` {
			t.Fatalf("expected conditional If-Match rollback, got newETag=%q ifMatch=%q", newETag, mock.lastIfMatch)
		}

		mock.mu.Lock()
		live := append([]byte(nil), mock.policy...)
		mock.mu.Unlock()
		if err := VerifyUnmanagedPreserved([]byte(complexSamplePolicyHuJSON), live, 901); err != nil {
			t.Fatalf("rollback modified unmanaged content: %v", err)
		}
		if strings.Contains(string(live), `"901"`) {
			t.Fatalf("region 901 still present after rollback:\n%s", string(live))
		}
	})

	t.Run("rollback_restores_previous_region_config", func(t *testing.T) {
		prev := validRegion901()
		upgraded := validRegion901()
		upgraded.Nodes[0].DERPPort = 8443

		withUpgraded, err := PatchManagedDERPRegion([]byte(complexSamplePolicyHuJSON), upgraded)
		if err != nil {
			t.Fatalf("setup failed: %v", err)
		}
		mock := &mockControlPlaneServer{
			policy: withUpgraded,
			etag:   `"etag-upgraded"`,
		}
		srv := httptest.NewServer(mock.handler())
		defer srv.Close()

		client, err := NewTailscalePolicyClient(srv.URL, "example.com", "tskey-api-test-REDACTED", srv.Client())
		if err != nil {
			t.Fatalf("NewTailscalePolicyClient failed: %v", err)
		}

		if _, err := client.RollbackManagedDERP(context.Background(), 901, &prev); err != nil {
			t.Fatalf("RollbackManagedDERP(restore) failed: %v", err)
		}

		mock.mu.Lock()
		live := string(mock.policy)
		mock.mu.Unlock()
		if !strings.Contains(live, `"DERPPort": 443`) || strings.Contains(live, `"DERPPort": 8443`) {
			t.Fatalf("expected DERPPort restored to 443, got:\n%s", live)
		}
	})

	t.Run("rollback_aborts_with_412_on_concurrent_edit", func(t *testing.T) {
		with901, err := PatchManagedDERPRegion([]byte(complexSamplePolicyHuJSON), validRegion901())
		if err != nil {
			t.Fatalf("setup failed: %v", err)
		}

		var getHits atomic.Int32
		var postHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				getHits.Add(1)
				w.Header().Set("ETag", `"etag-before-race"`)
				w.Header().Set("Content-Type", "application/hujson")
				_, _ = w.Write(with901)
				return
			}
			postHits.Add(1)
			w.WriteHeader(http.StatusPreconditionFailed)
		}))
		defer srv.Close()

		client, err := NewTailscalePolicyClient(srv.URL, "example.com", "tskey-api-test-REDACTED", srv.Client())
		if err != nil {
			t.Fatalf("NewTailscalePolicyClient failed: %v", err)
		}

		_, err = client.RollbackManagedDERP(context.Background(), 901, nil)
		if !errors.Is(err, ErrPolicyConflict) {
			t.Fatalf("expected ErrPolicyConflict on rollback 412, got %v", err)
		}
		if getHits.Load() != 1 || postHits.Load() != 1 {
			t.Fatalf("expected 1 GET and 1 POST without retry, got get=%d post=%d", getHits.Load(), postHits.Load())
		}
	})

	t.Run("rollback_noop_when_region_absent", func(t *testing.T) {
		mock := &mockControlPlaneServer{
			policy: []byte(complexSamplePolicyHuJSON),
			etag:   `"etag-clean"`,
		}
		srv := httptest.NewServer(mock.handler())
		defer srv.Close()

		client, err := NewTailscalePolicyClient(srv.URL, "example.com", "tskey-api-test-REDACTED", srv.Client())
		if err != nil {
			t.Fatalf("NewTailscalePolicyClient failed: %v", err)
		}

		etag, err := client.RollbackManagedDERP(context.Background(), 901, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if etag != `"etag-clean"` || mock.postCount.Load() != 0 {
			t.Fatalf("expected no-op with 0 POSTs, got etag=%q posts=%d", etag, mock.postCount.Load())
		}
	})
}

func TestExportDERPPatch_ReadOnlyNoWriteCalls(t *testing.T) {
	mock := &mockControlPlaneServer{
		policy: []byte(complexSamplePolicyHuJSON),
		etag:   `"etag-ro"`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Fatalf("unexpected write API call %s %s during read-only ExportDERPPatch workflow", r.Method, r.URL.Path)
		}
		mock.handler().ServeHTTP(w, r)
	}))
	defer srv.Close()

	client, err := NewTailscalePolicyClient(srv.URL, "example.com", "tskey-api-test-REDACTED", srv.Client())
	if err != nil {
		t.Fatalf("NewTailscalePolicyClient failed: %v", err)
	}

	before, _, _, err := client.GetPolicyHuJSON(context.Background())
	if err != nil {
		t.Fatalf("GetPolicyHuJSON failed: %v", err)
	}
	after, err := PatchManagedDERPRegion(before, validRegion901())
	if err != nil {
		t.Fatalf("PatchManagedDERPRegion failed: %v", err)
	}

	exported, err := ExportDERPPatch(before, after, 901)
	if err != nil {
		t.Fatalf("ExportDERPPatch failed: %v", err)
	}

	for _, want := range []string{
		"READ_ONLY_EXPORT",
		"RegionID: 901",
		"Action: ADD",
		"## HuJSON Region Snippet",
		"## Unified Diff",
		"--- policy.before.hujson",
		"+++ policy.after.hujson",
		"@@",
		`+      "901": {`,
		"derp901.example.com",
	} {
		if !strings.Contains(exported, want) {
			t.Fatalf("exported patch missing %q:\n%s", want, exported)
		}
	}
	if strings.Contains(exported, `-"acls"`) || strings.Contains(exported, `"ip": ["tcp:8080", "tcp:443"]`+"\n") {
		t.Fatalf("exported diff unexpectedly touched unmanaged sections or stripped trailing commas:\n%s", exported)
	}
	if mock.postCount.Load() != 0 {
		t.Fatalf("expected 0 POST calls, got %d", mock.postCount.Load())
	}
}

func TestOAuthScopesAndSecretRedaction(t *testing.T) {
	t.Run("scope_validation_table", func(t *testing.T) {
		tests := []struct {
			name    string
			scopes  []string
			wantErr bool
		}{
			{
				name:   "valid_exact_minimum_scopes",
				scopes: []string{"policy_file", "devices:core:read", "devices:posture_attributes"},
			},
			{
				name:    "reject_empty_scopes",
				scopes:  nil,
				wantErr: true,
			},
			{
				name:    "reject_blank_entry",
				scopes:  []string{"policy_file", "   ", "devices:core:read", "devices:posture_attributes"},
				wantErr: true,
			},
			{
				name:    "reject_missing_posture_attributes",
				scopes:  []string{"policy_file", "devices:core:read"},
				wantErr: true,
			},
			{
				name:    "reject_missing_devices_core_read",
				scopes:  []string{"policy_file", "devices:posture_attributes"},
				wantErr: true,
			},
			{
				name:    "reject_overbroad_all",
				scopes:  []string{"all"},
				wantErr: true,
			},
			{
				name:    "reject_overbroad_all_alongside_required",
				scopes:  []string{"policy_file", "devices:core:read", "devices:posture_attributes", "all"},
				wantErr: true,
			},
			{
				name:    "reject_overbroad_wildcard",
				scopes:  []string{"*"},
				wantErr: true,
			},
			{
				name:    "reject_overbroad_devices_core_write",
				scopes:  []string{"policy_file", "devices:core", "devices:posture_attributes"},
				wantErr: true,
			},
			{
				name:    "reject_auth_keys_privilege_escalation",
				scopes:  []string{"policy_file", "devices:core:read", "devices:posture_attributes", "auth_keys"},
				wantErr: true,
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				_, err := ValidateOAuthScopes(tc.scopes)
				if tc.wantErr {
					if !errors.Is(err, ErrInvalidOAuthScope) {
						t.Fatalf("expected ErrInvalidOAuthScope, got %v", err)
					}
					return
				}
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			})
		}
	})

	t.Run("secret_and_token_redaction_T40", func(t *testing.T) {
		const synthSecret = "synth-oauth-secret-do-not-leak-9911"
		const synthAccessToken = "tskey-api-test-REDACTED-token-7744"

		// 1. Successful token exchange & server returning valid scopes.
		srvOK := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseForm(); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if r.PostForm.Get("client_secret") != synthSecret {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600,"scope":"policy_file devices:core:read devices:posture_attributes"}`, synthAccessToken)
		}))
		defer srvOK.Close()

		cfg := OAuthConfig{
			TokenURL:     srvOK.URL,
			ClientID:     "cid-test-01",
			ClientSecret: synthSecret,
			Scopes:       []string{"policy_file", "devices:core:read", "devices:posture_attributes"},
		}

		tok, err := FetchOAuthToken(context.Background(), srvOK.Client(), cfg)
		if err != nil {
			t.Fatalf("FetchOAuthToken failed: %v", err)
		}
		if tok.AccessToken() != synthAccessToken {
			t.Fatalf("unexpected access token mismatch")
		}

		// Verify all string/log/JSON representations redact secrets completely.
		var slogBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&slogBuf, nil))
		logger.Info("oauth check", "cfg", cfg, "tok", tok)

		cfgJSON, err := json.Marshal(cfg)
		if err != nil {
			t.Fatalf("marshal cfg failed: %v", err)
		}
		tokJSON, err := json.Marshal(tok)
		if err != nil {
			t.Fatalf("marshal tok failed: %v", err)
		}

		outputs := []string{
			cfg.RedactedSummary(),
			cfg.String(),
			fmt.Sprintf("%#v", cfg),
			string(cfgJSON),
			tok.RedactedSummary(),
			tok.String(),
			fmt.Sprintf("%#v", tok),
			string(tokJSON),
			slogBuf.String(),
		}
		for i, out := range outputs {
			if strings.Contains(out, synthSecret) {
				t.Fatalf("output[%d] leaked clientSecret: %s", i, out)
			}
			if strings.Contains(out, synthAccessToken) {
				t.Fatalf("output[%d] leaked accessToken: %s", i, out)
			}
		}

		// 2. Error paths where server echoes secret/token must still redact them.
		srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/token-echo" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = fmt.Fprintf(w, "rejected client_secret=%s token=%s", synthSecret, synthAccessToken)
				return
			}
			if r.URL.Path == "/token-overbroad" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600,"scope":"all"}`, synthAccessToken)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = fmt.Fprintf(w, "denied Authorization: Bearer %s with %s", synthAccessToken, synthSecret)
		}))
		defer srvErr.Close()

		badCfg := cfg
		badCfg.TokenURL = srvErr.URL + "/token-echo"
		_, err = FetchOAuthToken(context.Background(), srvErr.Client(), badCfg)
		if err == nil {
			t.Fatalf("expected error from failing OAuth endpoint")
		}
		if strings.Contains(err.Error(), synthSecret) || strings.Contains(err.Error(), synthAccessToken) {
			t.Fatalf("OAuth error leaked secret/token: %v", err)
		}

		overbroadCfg := cfg
		overbroadCfg.TokenURL = srvErr.URL + "/token-overbroad"
		_, err = FetchOAuthToken(context.Background(), srvErr.Client(), overbroadCfg)
		if !errors.Is(err, ErrInvalidOAuthScope) {
			t.Fatalf("expected ErrInvalidOAuthScope when server grants 'all', got %v", err)
		}
		if strings.Contains(err.Error(), synthSecret) || strings.Contains(err.Error(), synthAccessToken) {
			t.Fatalf("overbroad scope error leaked secret/token: %v", err)
		}

		client, err := NewTailscalePolicyClient(srvErr.URL, "example.com", synthAccessToken, srvErr.Client())
		if err != nil {
			t.Fatalf("NewTailscalePolicyClient failed: %v", err)
		}
		client.secrets = append(client.secrets, synthSecret)

		if strings.Contains(client.RedactedSummary(), synthAccessToken) || strings.Contains(client.String(), synthAccessToken) {
			t.Fatalf("client summary leaked accessToken")
		}
		_, _, _, err = client.GetPolicyHuJSON(context.Background())
		if err == nil || strings.Contains(err.Error(), synthAccessToken) || strings.Contains(err.Error(), synthSecret) {
			t.Fatalf("GetPolicyHuJSON error leaked secret/token: %v", err)
		}
		_, err = client.PutPolicyHuJSONIfMatch(context.Background(), []byte(complexSamplePolicyHuJSON), `"etag-1"`)
		if err == nil || strings.Contains(err.Error(), synthAccessToken) || strings.Contains(err.Error(), synthSecret) {
			t.Fatalf("PutPolicyHuJSONIfMatch error leaked secret/token: %v", err)
		}
	})
}

func TestControlPlaneInterfacesAndHeadscaleStub(t *testing.T) {
	mock := &mockControlPlaneServer{
		policy: []byte(complexSamplePolicyHuJSON),
		etag:   `"etag-iface"`,
	}
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	tsClient, err := NewTailscalePolicyClient(srv.URL, "example.com", "tskey-api-test-REDACTED", srv.Client())
	if err != nil {
		t.Fatalf("NewTailscalePolicyClient failed: %v", err)
	}

	var readProvider ControlPlaneReadProvider = tsClient
	var writeProvider ControlPlaneWriteProvider = tsClient

	if readProvider.Type() != "tailscale" {
		t.Fatalf("got Type()=%q, want tailscale", readProvider.Type())
	}
	nodes, err := readProvider.DiscoverNodes(context.Background())
	if err != nil || len(nodes) != 1 || nodes[0].NodeID != "n12345" {
		t.Fatalf("DiscoverNodes unexpected result: nodes=%+v err=%v", nodes, err)
	}
	derpSnap, err := readProvider.CurrentDERPMap(context.Background())
	if err != nil || derpSnap.OmitDefaultRegions || len(derpSnap.Regions) != 1 || derpSnap.Regions[900].RegionCode != "unmanaged" {
		t.Fatalf("CurrentDERPMap unexpected result: snap=%+v err=%v", derpSnap, err)
	}

	raw, etag, err := writeProvider.GetPolicyWithETag(context.Background())
	if err != nil || etag != `"etag-iface"` || len(raw) == 0 {
		t.Fatalf("GetPolicyWithETag failed: etag=%q err=%v", etag, err)
	}

	var hsRead ControlPlaneReadProvider = &HeadscaleStubProvider{Endpoint: "https://headscale.example.com"}
	var hsWrite ControlPlaneWriteProvider = &HeadscaleStubProvider{Endpoint: "https://headscale.example.com"}

	if hsRead.Type() != "headscale" {
		t.Fatalf("got Headscale Type()=%q, want headscale", hsRead.Type())
	}
	if _, err := hsRead.DiscoverNodes(context.Background()); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("expected ErrNotImplemented from HeadscaleStubProvider.DiscoverNodes, got %v", err)
	}
	if _, err := hsRead.CurrentDERPMap(context.Background()); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("expected ErrNotImplemented from HeadscaleStubProvider.CurrentDERPMap, got %v", err)
	}
	if _, _, err := hsWrite.GetPolicyWithETag(context.Background()); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("expected ErrNotImplemented from HeadscaleStubProvider.GetPolicyWithETag, got %v", err)
	}
	if _, err := hsWrite.PutPolicyIfMatch(context.Background(), []byte(`{}`), `"etag"`); !errors.Is(err, ErrNotImplemented) {
		t.Fatalf("expected ErrNotImplemented from HeadscaleStubProvider.PutPolicyIfMatch, got %v", err)
	}
}

func TestNewTailscalePolicyClientWithOAuth_AndRedirectBlock(t *testing.T) {
	const synthSecret = "tskey-auth-test-REDACTED-oauth-secret"
	const synthToken = "tskey-api-test-REDACTED-oauth-access"

	mock := &mockControlPlaneServer{
		policy: []byte(complexSamplePolicyHuJSON),
		etag:   `"etag-oauth-1"`,
	}

	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/oauth/token":
			if err := r.ParseForm(); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if r.PostForm.Get("client_secret") != synthSecret {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"access_token":%q,"token_type":"Bearer","expires_in":3600,"scope":"policy_file devices:core:read devices:posture_attributes"}`, synthToken)
		case "/redirect-trap/api/v2/tailnet/example.com/acl":
			http.Redirect(w, r, "https://untrusted.example.com/steal", http.StatusFound)
		default:
			if r.Header.Get("Authorization") != "Bearer "+synthToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			mock.handler().ServeHTTP(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewTailscalePolicyClientWithOAuth(
		context.Background(),
		srv.URL,
		"example.com",
		OAuthConfig{
			TokenURL:     srv.URL + "/api/v2/oauth/token",
			ClientID:     "cid-g05-test",
			ClientSecret: synthSecret,
			Scopes:       []string{"policy_file", "devices:core:read", "devices:posture_attributes"},
		},
		srv.Client(),
	)
	if err != nil {
		t.Fatalf("NewTailscalePolicyClientWithOAuth failed: %v", err)
	}

	raw, etag, _, err := client.GetPolicyHuJSON(context.Background())
	if err != nil {
		t.Fatalf("GetPolicyHuJSON failed: %v", err)
	}
	patched, err := PatchManagedDERPRegion(raw, validRegion901())
	if err != nil {
		t.Fatalf("PatchManagedDERPRegion failed: %v", err)
	}
	newETag, err := client.PutPolicyHuJSONIfMatch(context.Background(), patched, etag)
	if err != nil {
		t.Fatalf("PutPolicyHuJSONIfMatch failed: %v", err)
	}
	if newETag == "" {
		t.Fatalf("expected non-empty newETag")
	}

	// Verify invalid, empty, whitespace-only, non-object, or empty {} HuJSON is rejected client-side before sending POST.
	beforePosts := mock.postCount.Load()
	for _, badBody := range [][]byte{
		[]byte(`{bad hujson`),
		nil,
		[]byte(""),
		[]byte("   \n\t "),
		[]byte("{}"),
		[]byte("{\n  // comment only\n}"),
		[]byte(`[]`),
	} {
		if _, err := client.PutPolicyHuJSONIfMatch(context.Background(), badBody, newETag); err == nil {
			t.Fatalf("expected error for empty/invalid HuJSON payload %q", string(badBody))
		}
	}
	if mock.postCount.Load() != beforePosts {
		t.Fatalf("invalid/empty HuJSON triggered unexpected POST (before=%d after=%d)", beforePosts, mock.postCount.Load())
	}

	// Verify HTTP/1.1 is pinned without mutating caller's original transport (G05 §3.3).
	if tr, ok := client.httpClient.Transport.(*http.Transport); !ok || tr.ForceAttemptHTTP2 || tr.TLSNextProto == nil {
		t.Fatalf("expected cloned HTTP/1.1-pinned *http.Transport, got %#v", client.httpClient.Transport)
	}
	origTransport := &http.Transport{ForceAttemptHTTP2: true}
	origClient := &http.Client{Transport: origTransport}
	pinnedClient := prepareHTTPClient(origClient)
	pinnedTr, ok := pinnedClient.Transport.(*http.Transport)
	if !ok || pinnedTr == origTransport || pinnedTr.ForceAttemptHTTP2 || pinnedTr.TLSNextProto == nil || len(pinnedTr.TLSNextProto) != 0 {
		t.Fatalf("expected cloned HTTP/1.1 transport on prepareHTTPClient, got %#v", pinnedClient.Transport)
	}
	if !origTransport.ForceAttemptHTTP2 {
		t.Fatalf("prepareHTTPClient mutated caller's original *http.Transport")
	}

	// Verify HTTP redirects are blocked to avoid credential forwarding (PRD 8.1.2).
	redirectClient, err := NewTailscalePolicyClient(srv.URL+"/redirect-trap", "example.com", synthToken, srv.Client())
	if err != nil {
		t.Fatalf("NewTailscalePolicyClient(redirect) failed: %v", err)
	}
	_, _, _, err = redirectClient.GetPolicyHuJSON(context.Background())
	if !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("expected ErrRedirectBlocked on HTTP redirect, got %v", err)
	}
	_ = srv
}

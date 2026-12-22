package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/molicherry/Tailnet-Observer/internal/ingest"
	"github.com/molicherry/Tailnet-Observer/internal/storage"
	"github.com/molicherry/Tailnet-Observer/pkg/protocol"
)

const publicCookie = "__Host-observer_tunnel_web"

// OriginWebScope includes both the private binding and the exact HTTPS host.
// Private stores do not have this prefix and cannot use the CLI initializer.
func OriginWebScope(cfg PrivateConfig, host string) string {
	target := ingest.Target(cfg.Namespace)
	if target == nil || !protocol.ValidTunnelHost(host) || strings.EqualFold(target.Hostname(), host) {
		return ""
	}
	sum := sha256.Sum256([]byte("observer/public-web/v1/" + WebScope(cfg) + "/" + host))
	return "origin-web/" + hex.EncodeToString(sum[:])
}

func strongOriginPassword(form passwordForm) bool {
	if !form.valid() || utf8.RuneCountInString(form.Password) < 20 || strings.Contains(strings.ToLower(form.Password), strings.ToLower(form.Username)) {
		return false
	}
	chars := make(map[rune]bool)
	var groups [4]bool
	for _, c := range form.Password {
		if !unicode.IsPrint(c) {
			return false
		}
		chars[c] = true
		switch {
		case unicode.IsLower(c):
			groups[0] = true
		case unicode.IsUpper(c):
			groups[1] = true
		case unicode.IsNumber(c):
			groups[2] = true
		default:
			groups[3] = true
		}
	}
	var total int
	for _, ok := range groups {
		if ok {
			total++
		}
	}
	return total >= 3 && len(chars) >= 10
}

// InitializePublicWeb is local-only. There is no public account-setup route.
func InitializePublicWeb(ctx context.Context, accounts *storage.WebAuth, cfg PrivateConfig, host, username string, password []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if accounts == nil || !accounts.BoundTo(OriginWebScope(cfg, host)) || len(password) > 512 || !strongOriginPassword(passwordForm{Username: username, Password: string(password)}) {
		return storage.ErrWebDenied
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	hash := passwordHash(string(password), salt)
	defer clear(hash)
	return accounts.InitializeOriginAccount(ctx, storage.WebAccount{Username: username, Salt: salt, Hash: hash})
}

func originDashboard(ctx context.Context, db *storage.Store, cfg PrivateConfig, host string, accounts *storage.WebAuth, assets fs.FS) (http.Handler, error) {
	if db == nil || accounts == nil || assets == nil || !accounts.BoundTo(OriginWebScope(cfg, host)) ||
		cfg.Collectors != nil && !cfg.Collectors.BoundTo(WebScope(cfg)) {
		return nil, storage.ErrWebDenied
	}
	stat, err := fs.Stat(assets, "index.html")
	if err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
		return nil, errors.New("missing origin dashboard")
	}
	user, _, err := accounts.Account(ctx, "", time.Now())
	if err != nil || user.Username == "" {
		return nil, storage.ErrWebDenied
	}
	// Only the read selector is needed for the browser projection.
	selector := PrivateConfig{Namespace: cfg.Namespace, AgentID: cfg.AgentID, ReaderNodeID: cfg.ReaderNodeID, Collectors: cfg.Collectors, liteOnly: true}
	return &dashboardAPI{cfg: selector, db: db, accounts: accounts, assets: assets, host: host, origin: "https://" + host,
		cookie: publicCookie, secure: true, public: true, now: time.Now, passwordBusy: make(chan struct{}, 1),
		apiLimit: webBudget{max: 60, period: time.Minute}, historyLimit: historyBudget(), passwordLimit: webBudget{max: 5, period: time.Minute}}, nil
}

package testutil

// WindowsTargetCase is an independent expectation for both the runtime
// classifier and the native Installer's restricted test session.
type WindowsTargetCase struct {
	Name                 string
	Major, Build         uint32
	Product              byte
	Native, Installation string
	Client, Server       bool
}

func WindowsTargets() []WindowsTargetCase {
	return []WindowsTargetCase{
		{"win10", 10, 19045, 1, "amd64", "Client", true, false},
		{"win11", 10, 26100, 1, "amd64", "Client", true, false},
		{"server2022", 10, 20348, 3, "amd64", "Server", false, true},
		{"server2025", 10, 26100, 3, "amd64", "Server", false, true},
		{"dc2022", 10, 20348, 2, "amd64", "Server", false, false},
		{"dc2025", 10, 26100, 2, "amd64", "Server", false, false},
		{"server2019", 10, 17763, 3, "amd64", "Server", false, false},
		{"server_future", 10, 26101, 3, "amd64", "Server", false, false},
		{"unknown_product", 10, 26100, 0, "amd64", "Server", false, false},
		{"wrong_major", 6, 26100, 3, "amd64", "Server", false, false},
		{"server_core", 10, 20348, 3, "amd64", "Server Core", false, false},
		{"server_nano", 10, 26100, 3, "amd64", "Nano Server", false, false},
		{"missing_edition", 10, 26100, 3, "amd64", "", false, false},
		{"client_on_server", 10, 26100, 3, "amd64", "Client", false, false},
		{"server_arm64", 10, 26100, 3, "arm64", "Server", false, false},
		{"win11_arm64", 10, 26100, 1, "arm64", "Client", false, false},
	}
}

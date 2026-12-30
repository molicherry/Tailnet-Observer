package pinned

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Lite and Server keep their own pin. Each Full target derives its isolated
// read-only build list outside the source tree.
func WindowsAgentModule(work string) (string, error) {
	return matchingClientModule(work, "windows-agent")
}

func AndroidModule(work string) (string, error) {
	return matchingClientModule(work, "full")
}

func LinuxAgentModule(work string) (string, error) {
	return matchingClientModule(work, "linux-full")
}

func matchingClientModule(work, name string) (string, error) {
	mod, err := os.ReadFile(filepath.Join(Integration, "go.mod"))
	if err != nil {
		return "", err
	}
	sum, err := os.ReadFile(filepath.Join(Integration, "go.sum"))
	if err != nil {
		return "", err
	}
	src := strings.ReplaceAll(string(mod), "\r\n", "\n")
	old := strings.Replace(OfficialModule, "@", " ", 1)
	next := strings.Replace(WindowsModule, "@", " ", 1)
	if strings.Count(src, "\t"+old+"\n") != 1 {
		return "", errors.New("unexpected shared LocalAPI dependency")
	}
	path, err := filepath.Abs(filepath.Join(work, name))
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(path+".mod", []byte(strings.Replace(src, "\t"+old+"\n", "\t"+next+"\n", 1)), 0600); err != nil {
		return "", err
	}
	sums := fmt.Appendf(sum, "\n%s %s\n%s/go.mod %s\n", next, WindowsSum, next, WindowsModSum)
	if err := os.WriteFile(path+".sum", sums, 0600); err != nil {
		return "", err
	}
	return path + ".mod", nil
}

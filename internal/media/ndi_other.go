//go:build !windows

package media

import "fmt"

func detectNDIRuntimeDLL() string {
	return ""
}

func runSilentNDIInstaller(_ string) error {
	return fmt.Errorf("otomatik NDI bileşeni kurulumu yalnızca Windows üzerinde desteklenir")
}

type ndiSender struct {
	name string
}

func startNDISender(_, _ string, _, _, _, _ int, _ string) (*ndiSender, error) {
	return nil, fmt.Errorf("yerleşik NDI gönderici yalnızca Windows üzerinde desteklenir")
}

func (s *ndiSender) BoundPort() int {
	return 0
}

func (s *ndiSender) matches(_ string, _, _, _, _ int) bool {
	return false
}

func (s *ndiSender) Stop() {}

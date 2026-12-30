//go:build !windows

package media

import (
	"fmt"

	"bioplayout-go/internal/domain"
)

func detectNDIRuntimeDLL() string {
	return ""
}

func runSilentNDIInstaller(_ string) error {
	return fmt.Errorf("otomatik NDI bileşeni kurulumu yalnızca Windows üzerinde desteklenir")
}

type ndiSender struct {
	id   string
	name string
}

func startNDISender(_, _ string, _, _, _, _ int, _ string) (*ndiSender, error) {
	return nil, fmt.Errorf("yerleşik NDI gönderici yalnızca Windows üzerinde desteklenir")
}

func startNDISenderRational(_, _ string, _, _, _, _, _ int, _ bool) (*ndiSender, error) {
	return nil, fmt.Errorf("yerleşik NDI gönderici yalnızca Windows üzerinde desteklenir")
}

func (s *ndiSender) ConsumerID() string   { return "ndi:" + s.id }
func (s *ndiSender) ConsumerName() string { return s.name }
func (s *ndiSender) ConsumerType() string { return "ndi" }
func (s *ndiSender) BoundPort() int       { return 0 }

func (s *ndiSender) OnVideoFrame(_ RawVideoFrame) {}
func (s *ndiSender) OnAudioChunk(_ RawAudioChunk) {}

func (s *ndiSender) SyncStatus() domain.AVSyncStatus {
	return domain.AVSyncStatus{ID: s.id, Name: s.name, Type: "ndi", ClockSource: "stage2_pts"}
}

func (s *ndiSender) matches(_ string, _, _, _, _ int) bool                  { return false }
func (s *ndiSender) matchesRational(_ string, _, _, _, _ int, _ bool) bool { return false }
func (s *ndiSender) Stop()                                                  {}

//go:build !windows

package main

type trayOptions struct {
	Tooltip   string
	OnOpen    func()
	OnOverlay func()
	OnQuit    func()
}

type systemTray struct{}

func startSystemTray(_ trayOptions) *systemTray {
	return &systemTray{}
}

func (t *systemTray) ShowBalloon(_, _ string) {}

func (t *systemTray) Close() {}

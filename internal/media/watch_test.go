package media

import (
	"net/http/httptest"
	"strings"
	"testing"

	"bioplayout-go/internal/domain"
)

func TestResolveWatchTarget(t *testing.T) {
	caps := domain.MediaCapabilities{HasNDI: false}

	hlsInfo := ResolveWatchTarget(domain.OutputTarget{
		Type: "hls",
		URL:  "data/hls/live.m3u8",
	}, "data/hls", caps)
	if !hlsInfo.Watchable || hlsInfo.Mode != "browser" || hlsInfo.PlayURL != "/player?src=%2Fhls%2Flive.m3u8" {
		t.Fatalf("unexpected HLS watch info: %+v", hlsInfo)
	}

	udpInfo := ResolveWatchTarget(domain.OutputTarget{
		Type: "udp",
		URL:  "udp://239.0.0.1:1234",
	}, "data/hls", caps)
	if !udpInfo.Watchable || udpInfo.Mode != "player" || udpInfo.PlayURL != "udp://@239.0.0.1:1234" {
		t.Fatalf("unexpected UDP watch info: %+v", udpInfo)
	}

	for _, raw := range []string{"udp://@239.0.0.1:1234", "udp://239.0.0.1:1234?pkt_size=1316"} {
		if got := formatUDPForVLC(raw); got != "udp://@239.0.0.1:1234" {
			t.Fatalf("formatUDPForVLC(%q) = %q, want udp://@239.0.0.1:1234", raw, got)
		}
	}
	if got := formatUDPForVLC("udp://@:1234"); got != "udp://@:1234" {
		t.Fatalf("formatUDPForVLC(udp://@:1234) = %q, want udp://@:1234", got)
	}

	srtInfo := ResolveWatchTarget(domain.OutputTarget{
		Type: "srt",
		URL:  "srt://0.0.0.0:9000?mode=listener",
	}, "data/hls", caps)
	if !srtInfo.Watchable || !strings.Contains(srtInfo.PlayURL, "srt://127.0.0.1:9000") || !strings.Contains(srtInfo.PlayURL, "mode=caller") {
		t.Fatalf("unexpected SRT watch info: %+v", srtInfo)
	}

	ytInfo := ResolveWatchTarget(domain.OutputTarget{
		Type: "youtube",
		URL:  "rtmp://a.rtmp.youtube.com/live2",
	}, "data/hls", caps)
	if ytInfo.Watchable {
		t.Fatalf("youtube remote ingest should not be locally watchable: %+v", ytInfo)
	}

	ndiNoBridge := ResolveWatchTarget(domain.OutputTarget{
		Type: "ndi",
		URL:  "BIO_PLAYOUT_1",
	}, "data/hls", caps)
	if ndiNoBridge.Watchable {
		t.Fatalf("NDI without libndi or bridge_url should not be locally watchable")
	}

	ndiBridge := ResolveWatchTarget(domain.OutputTarget{
		Type:      "ndi",
		URL:       "BIO_PLAYOUT_1",
		BridgeURL: "udp://239.0.0.1:1235",
	}, "data/hls", caps)
	if !ndiBridge.Watchable || ndiBridge.PlayURL != "udp://@239.0.0.1:1235" {
		t.Fatalf("NDI with bridge_url should be watchable via VLC: %+v", ndiBridge)
	}
}

func TestIsLocalClientRequestAndM3U(t *testing.T) {
	reqLocal := httptest.NewRequest("POST", "/api/media/outputs/watch", nil)
	reqLocal.RemoteAddr = "127.0.0.1:54321"
	if !IsLocalClientRequest(reqLocal) {
		t.Fatalf("expected 127.0.0.1 to be local")
	}

	reqProxied := httptest.NewRequest("POST", "/api/media/outputs/watch", nil)
	reqProxied.RemoteAddr = "127.0.0.1:54321"
	reqProxied.Header.Set("X-Forwarded-For", "203.0.113.10")
	if IsLocalClientRequest(reqProxied) {
		t.Fatalf("expected external X-Forwarded-For to be non-local")
	}

	m3u := BuildM3UContent("UDP MPEG-TS", "udp://@239.0.0.1:1234")
	if !strings.HasPrefix(m3u, "#EXTM3U\n#EXTINF:-1,UDP MPEG-TS\nudp://@239.0.0.1:1234\n") {
		t.Fatalf("unexpected M3U output: %q", m3u)
	}
}

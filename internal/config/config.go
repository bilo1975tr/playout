package config

import (
	"fmt"
	"os"
	"path/filepath"

	"bioplayout-go/internal/domain"
	"gopkg.in/yaml.v3"
)

// Config holds all runtime configuration for the Go Playout MVP.
type Config struct {
	Channel  ChannelConfig   `yaml:"channel"`
	Server   ServerConfig    `yaml:"server"`
	Media    MediaConfig     `yaml:"media"`
	Overlay  OverlayDefaults `yaml:"overlay"`
	PSA      PSAConfig       `yaml:"psa"`
	Weather  WeatherConfig   `yaml:"weather"`
	Storage  StorageConfig   `yaml:"storage"`
	Policy   PlayoutDefaults `yaml:"policy"`
	Update   UpdateConfig    `yaml:"update"`
}

type ChannelConfig struct {
	ID       string `yaml:"id"`
	Name     string `yaml:"name"`
	Timezone string `yaml:"timezone"`
}

type ServerConfig struct {
	ListenAddr string `yaml:"listen_addr"`
}

type MediaConfig struct {
	FFmpegBinary     string                `yaml:"ffmpeg_binary"`
	YtDlpBinary      string                `yaml:"yt_dlp_binary"`
	OutputMode       string                `yaml:"output_mode"` // legacy single-output fallback
	OutputTarget     string                `yaml:"output_target"`
	Outputs          []domain.OutputTarget `yaml:"outputs"`
	HLSDir           string                `yaml:"hls_dir"`
	Resolution       string                `yaml:"resolution"`
	FPS              int                   `yaml:"fps"`
	VideoBitrate     string                `yaml:"video_bitrate"`
	AudioBitrate     string                `yaml:"audio_bitrate"`
	Preset           string                `yaml:"preset"`
	AspectMode       string                `yaml:"aspect_mode"`    // fit | fill | stretch
	VideoCodec       string                `yaml:"video_codec"`    // h264 | h265
	HardwareAccel    string                `yaml:"hardware_accel"` // auto | nvenc | qsv | amf | cpu
	OverlayMode      string                `yaml:"overlay_mode"`   // html5 | burnin
	FailoverSource   string                `yaml:"failover_source"`
	MaxRestarts      int                   `yaml:"max_restarts"`
	EngineBackend    string                `yaml:"engine_backend"`     // auto | casparcg | ffmpeg
	CasparCGBinary   string                `yaml:"casparcg_binary"`
	CasparCGAMCPAddr string                `yaml:"casparcg_amcp_addr"`
	BootstrapSamples bool                  `yaml:"bootstrap_samples"`
	DryRunFFmpeg     bool                  `yaml:"dry_run_ffmpeg"`
}

type OverlayDefaults struct {
	LogoPath         string                  `yaml:"logo_path"`
	LogoPosition     string                  `yaml:"logo_position"`
	LogoScale        float64                 `yaml:"logo_scale"`
	LogoOpacity      float64                 `yaml:"logo_opacity"`
	GlobalScale      float64                 `yaml:"global_scale"`
	HiddenCategories []string                `yaml:"hidden_categories"`
	TickerMode       string                  `yaml:"ticker_mode"` // manual | news_only | news_weather_loop
	TickerItems      []string                `yaml:"ticker_items"`
	TickerSpeed      int                     `yaml:"ticker_speed"`
	NewsRefreshMin   int                     `yaml:"news_refresh_minutes"`
	NewsCacheFile    string                  `yaml:"news_cache_file"`
	NewsFeeds        []domain.NewsFeedSource `yaml:"news_feeds"`
	ClockVisible        bool                    `yaml:"clock_visible"`
	WeatherVisible      bool                    `yaml:"weather_visible"`
	ShowWeatherOnFiller bool                    `yaml:"show_weather_on_filler"`
}

type PSAConfig struct {
	MaxVideoAudioSec      int    `yaml:"max_video_audio_sec"`
	MaxLowerThirdSec      int    `yaml:"max_lower_third_sec"`
	PrimeTimeStart        string `yaml:"prime_time_start"`
	PrimeTimeEnd          string `yaml:"prime_time_end"`
	AutoInjectIntervalSec int    `yaml:"auto_inject_interval_sec"`
	OfficialSyncURL       string `yaml:"official_sync_url"`
	FFprobeBinary         string `yaml:"ffprobe_binary"`
	QuarantineDir         string `yaml:"quarantine_dir"`
	SpotsDir              string `yaml:"spots_dir"`
	AutoApproveVerified   bool   `yaml:"auto_approve_verified"`
}

type WeatherLocation struct {
	City      string  `yaml:"city"`
	District  string  `yaml:"district"`
	Latitude  float64 `yaml:"latitude"`
	Longitude float64 `yaml:"longitude"`
}

type WeatherConfig struct {
	Provider        string            `yaml:"provider"` // "open-meteo" or "mock"
	RefreshMinutes  int               `yaml:"refresh_minutes"`
	RotationSeconds int               `yaml:"rotation_seconds"`
	CacheFile       string            `yaml:"cache_file"`
	Locations       []WeatherLocation `yaml:"locations"`
}

type StorageConfig struct {
	PlaylistFile       string `yaml:"playlist_file"`
	PSACampaignFile    string `yaml:"psa_campaign_file"`
	AsRunFile          string `yaml:"asrun_file"`
	LibraryFile        string `yaml:"library_file"`
	LibraryFoldersFile string `yaml:"library_folders_file"`
	LibraryUploadsDir  string `yaml:"library_uploads_dir"`
	PolicyFile         string `yaml:"policy_file"`
}

type PlayoutDefaults struct {
	PlaylistLoopEnabled         bool    `yaml:"playlist_loop_enabled"`
	EndOfListMode               string  `yaml:"end_of_list_mode"`
	FillGapsWithFiller          bool    `yaml:"fill_gaps_with_filler"`
	InterruptLongProgramsForPSA bool    `yaml:"interrupt_long_programs_for_psa"`
	LongProgramMinSec           float64 `yaml:"long_program_min_sec"`
	PSAIntervalMin              int     `yaml:"psa_interval_min"`
	ShowWeatherOnFiller         bool    `yaml:"show_weather_on_filler"`
	StallTimeoutSec             int     `yaml:"stall_timeout_sec"`
	AutoBuild24hOnStart         bool    `yaml:"auto_build_24h_on_start"`
}

type UpdateConfig struct {
	Enabled              bool   `yaml:"enabled"`
	Repo                 string `yaml:"repo"` // "owner/repo" (auto-filled at build time if empty)
	CheckIntervalMinutes int    `yaml:"check_interval_minutes"`
	AllowPrerelease      bool   `yaml:"allow_prerelease"`
}

// Default returns safe operational defaults.
func Default() *Config {
	return &Config{
		Channel: ChannelConfig{
			ID:       "bio-tv-1",
			Name:     "BIO TV HD",
			Timezone: "Europe/Istanbul",
		},
		Server: ServerConfig{
			ListenAddr: ":3000",
		},
		Media: MediaConfig{
			FFmpegBinary: "ffmpeg",
			YtDlpBinary:  "yt-dlp",
			OutputMode:   "hls",
			OutputTarget: "data/hls/live.m3u8",
			OverlayMode:      "burnin",
			EngineBackend:    "auto",
			CasparCGAMCPAddr: "127.0.0.1:5250",
			Outputs: []domain.OutputTarget{
				{
					ID:      "out-hls",
					Name:    "Web Önizleme (HLS)",
					Type:    "hls",
					Enabled: true,
					URL:     "data/hls/live.m3u8",
				},
				{
					ID:      "out-youtube",
					Name:    "YouTube Live (RTMPS)",
					Type:    "youtube",
					Enabled: false,
					URL:     "rtmp://a.rtmp.youtube.com/live2",
				},
				{
					ID:      "out-facebook",
					Name:    "Facebook Live (RTMPS)",
					Type:    "facebook",
					Enabled: false,
					URL:     "rtmps://live-api-s.facebook.com:443/rtmp",
				},
				{
					ID:      "out-ndi",
					Name:    "NDI Çıkışı (BIO_PLAYOUT_1)",
					Type:    "ndi",
					Enabled: false,
					URL:     "BIO_PLAYOUT_1",
				},
				{
					ID:      "out-srt",
					Name:    "SRT Broadcast Çıkışı",
					Type:    "srt",
					Enabled: false,
					URL:     "srt://0.0.0.0:9000?mode=listener",
				},
				{
					ID:      "out-udp",
					Name:    "UDP MPEG-TS",
					Type:    "udp",
					Enabled: false,
					URL:     "udp://239.0.0.1:1234",
				},
			},
			HLSDir:           "data/hls",
			Resolution:       "1920x1080",
			FPS:              25,
			VideoBitrate:     "4500k",
			AudioBitrate:     "192k",
			Preset:           "veryfast",
			AspectMode:       "fit",
			FailoverSource:   "",
			MaxRestarts:      2,
			BootstrapSamples: false,
			DryRunFFmpeg:     false,
		},
		Overlay: OverlayDefaults{
			LogoPath:         "data/media/channel_logo.png",
			LogoPosition:     "top-right",
			LogoScale:        0.10,
			LogoOpacity:      0.92,
			GlobalScale:      1.0,
			HiddenCategories: []string{"Reklam", "Kamu Spotu"},
			TickerMode:       "news_weather_loop",
			TickerItems:      []string{},
			TickerSpeed:      75,
			NewsRefreshMin: 10,
			NewsCacheFile:  "data/news_cache.json",
			NewsFeeds: []domain.NewsFeedSource{
				{ID: "trt", Name: "TRT Haber", URL: "https://www.trthaber.com/sondakika.rss", Enabled: true},
				{ID: "ntv", Name: "NTV", URL: "https://www.ntv.com.tr/son-dakika.rss", Enabled: true},
				{ID: "bbc", Name: "BBC Türkçe", URL: "https://feeds.bbci.co.uk/turkce/rss.xml", Enabled: true},
				{ID: "ht", Name: "Habertürk", URL: "https://www.haberturk.com/rss", Enabled: false},
			},
			ClockVisible:        true,
			WeatherVisible:      true,
			ShowWeatherOnFiller: true,
		},
		PSA: PSAConfig{
			MaxVideoAudioSec:      0,
			MaxLowerThirdSec:      10,
			PrimeTimeStart:        "17:00",
			PrimeTimeEnd:          "22:00",
			AutoInjectIntervalSec: 0,
			OfficialSyncURL:       "https://www.rtuk.gov.tr/oncelikli-yayinlar/1687",
			FFprobeBinary:         "ffprobe",
			QuarantineDir:         "data/rtuk_quarantine",
			SpotsDir:              "data/rtuk_spots",
			AutoApproveVerified:   false,
		},
		Weather: WeatherConfig{
			Provider:        "open-meteo",
			RefreshMinutes:  15,
			RotationSeconds: 8,
			CacheFile:       "data/weather_cache.json",
			Locations: []WeatherLocation{
				{City: "İstanbul", District: "Beşiktaş", Latitude: 41.042, Longitude: 29.007},
				{City: "Ankara", District: "Çankaya", Latitude: 39.920, Longitude: 32.854},
				{City: "İzmir", District: "Konak", Latitude: 38.419, Longitude: 27.128},
				{City: "Tekirdağ", District: "Süleymanpaşa", Latitude: 40.978, Longitude: 27.511},
			},
		},
		Storage: StorageConfig{
			PlaylistFile:       "data/playlist.json",
			PSACampaignFile:    "data/psa_campaigns.json",
			AsRunFile:          "data/asrun_log.json",
			LibraryFile:        "data/library.json",
			LibraryFoldersFile: "data/library_folders.json",
			LibraryUploadsDir:  "data/media/uploads",
			PolicyFile:         "data/playout_policy.json",
		},
		Policy: PlayoutDefaults{
			PlaylistLoopEnabled:         true,
			EndOfListMode:               "filler",
			FillGapsWithFiller:          true,
			InterruptLongProgramsForPSA: true,
			LongProgramMinSec:           1200,
			PSAIntervalMin:              45,
			ShowWeatherOnFiller:         true,
			StallTimeoutSec:             8,
			AutoBuild24hOnStart:         true,
		},
		Update: UpdateConfig{
			Enabled:              true,
			Repo:                 "",
			CheckIntervalMinutes: 2,
			AllowPrerelease:      false,
		},
	}
}

// Load reads a YAML file and merges it onto defaults.
func Load(path string) (*Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, nil
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %q: %w", path, err)
	}

	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parse yaml %q: %w", path, err)
	}

	if port := os.Getenv("PORT"); port != "" {
		cfg.Server.ListenAddr = ":" + port
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Validate checks essential configuration constraints.
func (c *Config) Validate() error {
	if c.Server.ListenAddr == "" {
		return fmt.Errorf("server.listen_addr cannot be empty")
	}
	if c.Media.Resolution == "" {
		c.Media.Resolution = "1920x1080"
	}
	if c.Media.FPS <= 0 {
		c.Media.FPS = 25
	}
	if c.Media.Preset == "" {
		c.Media.Preset = "veryfast"
	}
	if c.Media.AspectMode == "" {
		c.Media.AspectMode = "fit"
	}
	if c.Media.EngineBackend == "" {
		c.Media.EngineBackend = "auto"
	}
	if c.Media.CasparCGAMCPAddr == "" {
		c.Media.CasparCGAMCPAddr = "127.0.0.1:5250"
	}
	if len(c.Media.Outputs) == 0 && c.Media.OutputMode != "" {
		c.Media.Outputs = []domain.OutputTarget{
			{
				ID:      "out-primary",
				Name:    "Ana Çıkış",
				Type:    c.Media.OutputMode,
				Enabled: true,
				URL:     c.Media.OutputTarget,
			},
		}
	}
	if c.Overlay.GlobalScale <= 0 {
		c.Overlay.GlobalScale = 1.0
	}
	if c.PSA.MaxVideoAudioSec < 0 {
		c.PSA.MaxVideoAudioSec = 0
	}
	if c.PSA.MaxLowerThirdSec <= 0 {
		c.PSA.MaxLowerThirdSec = 10
	}
	if c.Media.HLSDir != "" {
		if err := os.MkdirAll(filepath.Clean(c.Media.HLSDir), 0o755); err != nil {
			return fmt.Errorf("create hls dir: %w", err)
		}
	}
	return nil
}

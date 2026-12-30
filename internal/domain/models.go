package domain

import "time"

// MediaType classifies broadcast items so overlay rules and RTÜK checks apply automatically.
type MediaType string

const (
	MediaTypeProgram   MediaType = "program"
	MediaTypeFilm      MediaType = "film"
	MediaTypeSeries    MediaType = "series"
	MediaTypeDoc       MediaType = "documentary"
	MediaTypeNews      MediaType = "news"
	MediaTypeBumper    MediaType = "bumper"
	MediaTypeAd        MediaType = "ad"
	MediaTypePSA       MediaType = "psa"
	MediaTypeLive      MediaType = "live"
	MediaTypeFiller    MediaType = "filler"
	MediaTypeEmergency MediaType = "emergency"
)

// ScheduleMode determines how an item is triggered in the playout timeline.
type ScheduleMode string

const (
	ScheduleSequential ScheduleMode = "sequential"
	ScheduleHardTime   ScheduleMode = "hard_time"
	ScheduleSoftTime   ScheduleMode = "soft_time"
)

// PlaybackState represents the current transport state of the playout engine.
type PlaybackState string

const (
	StateStopped   PlaybackState = "STOPPED"
	StatePlaying   PlaybackState = "PLAYING"
	StatePaused    PlaybackState = "PAUSED"
	StateFailover  PlaybackState = "FAILOVER"
	StateEmergency PlaybackState = "EMERGENCY"
)

// AsRunStatus records the execution outcome of an aired item.
type AsRunStatus string

const (
	AsRunCompleted  AsRunStatus = "COMPLETED"
	AsRunSkipped    AsRunStatus = "SKIPPED"
	AsRunFailed     AsRunStatus = "FAILED"
	AsRunFailover   AsRunStatus = "FAILOVER"
	AsRunOverridden AsRunStatus = "OVERRIDDEN"
	AsRunStopped    AsRunStatus = "STOPPED"
)

// PlaylistItem represents a single broadcast segment in the rundown.
type PlaylistItem struct {
	ID              string       `json:"id"`
	Title           string       `json:"title"`
	Source          string       `json:"source"`
	MediaType       MediaType    `json:"media_type"`
	Category        string       `json:"category"`
	DurationSec     float64      `json:"duration_sec"`
	InMs            int64        `json:"in_ms"`
	OutMs           int64        `json:"out_ms"`
	ScheduleMode    ScheduleMode `json:"schedule_mode"`
	ScheduledAt     *time.Time   `json:"scheduled_at,omitempty"`
	EndTime         *time.Time   `json:"end_time,omitempty"`
	LogoVisible     *bool        `json:"logo_visible,omitempty"`
	TickerVisible   *bool        `json:"ticker_visible,omitempty"`
	RtukRating      string       `json:"rtuk_rating,omitempty"`
	Locked          bool         `json:"locked"`
	PSACampaignID   string       `json:"psa_campaign_id,omitempty"`
	LibraryItemID   string       `json:"library_item_id,omitempty"`
	ResumeOffsetSec float64      `json:"resume_offset_sec,omitempty"`
	ParentItemID    string       `json:"parent_item_id,omitempty"`
	SplitPartLabel  string       `json:"split_part_label,omitempty"`
	HealthStatus    string       `json:"health_status,omitempty"`
}

// LogoPosition defines standard corner presets or custom coordinates.
type LogoPosition string

const (
	LogoTopRight    LogoPosition = "top-right"
	LogoTopLeft     LogoPosition = "top-left"
	LogoBottomRight LogoPosition = "bottom-right"
	LogoBottomLeft  LogoPosition = "bottom-left"
	LogoCustom      LogoPosition = "custom"
)

// LogoConfig controls channel bug placement, scaling, opacity, and content-aware visibility.
type LogoConfig struct {
	Enabled          bool         `json:"enabled"`
	Path             string       `json:"path"`
	Position         LogoPosition `json:"position"`
	X                int          `json:"x"`
	Y                int          `json:"y"`
	Scale            float64      `json:"scale"`
	Opacity          float64      `json:"opacity"`
	HiddenCategories []string     `json:"hidden_categories"`
	HiddenMediaTypes []MediaType  `json:"hidden_media_types"`
}

// LowerThirdConfig controls the on-air lower third graphic banner.
type LowerThirdConfig struct {
	Visible     bool       `json:"visible"`
	Title       string     `json:"title"`
	Subtitle    string     `json:"subtitle"`
	BgColor     string     `json:"bg_color"`
	AccentColor string     `json:"accent_color"`
	TextColor   string     `json:"text_color"`
	DurationSec int        `json:"duration_sec"`
	TriggeredAt *time.Time `json:"triggered_at,omitempty"`
}

// NewsFeedSource configures an automatic RSS/Atom news feed for the broadcast ticker.
type NewsFeedSource struct {
	ID      string `json:"id" yaml:"id"`
	Name    string `json:"name" yaml:"name"`
	URL     string `json:"url" yaml:"url"`
	Enabled bool   `json:"enabled" yaml:"enabled"`
}

// TickerConfig controls the scrolling news/weather/announcement crawl.
type TickerConfig struct {
	Visible          bool             `json:"visible"`
	Mode             string           `json:"mode"` // "manual" | "news_only" | "news_weather_loop"
	Items            []string         `json:"items"`
	NewsItems        []string         `json:"news_items"`
	Feeds            []NewsFeedSource `json:"feeds"`
	LastNewsSync     *time.Time       `json:"last_news_sync,omitempty"`
	Speed            int              `json:"speed"` // pixels per second
	BgColor          string           `json:"bg_color"`
	TextColor        string           `json:"text_color"`
	Position         string           `json:"position"` // "bottom" or "top"
	HiddenCategories []string         `json:"hidden_categories"`
	HiddenMediaTypes []MediaType      `json:"hidden_media_types"`
}

// ClockConfig controls the broadcast clock bug.
type ClockConfig struct {
	Visible  bool   `json:"visible"`
	Format   string `json:"format"`
	Timezone string `json:"timezone"`
	Position string `json:"position"`
}

// WeatherOverlayConfig controls the on-air weather widget visibility and rotation.
type WeatherOverlayConfig struct {
	Visible         bool `json:"visible"`
	ShowOnFiller    bool `json:"show_on_filler"`
	RotationSeconds int  `json:"rotation_seconds"`
	ShowHumidity    bool `json:"show_humidity"`
	ShowWind        bool `json:"show_wind"`
}

// OverlayLayer represents a Z-ordered visual layer in the compositor stack.
type OverlayLayer struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Type    string  `json:"type"` // "logo", "lower_third", "ticker", "clock", "weather", "emergency"
	ZIndex  int     `json:"z_index"`
	Visible bool    `json:"visible"`
	Opacity float64 `json:"opacity"`
}

// OverlayConfig aggregates all graphic layers and individual widget configurations.
type OverlayConfig struct {
	Layers               []OverlayLayer       `json:"layers"`
	Logo                 LogoConfig           `json:"logo"`
	EffectiveLogoShow    bool                 `json:"effective_logo_show"`
	EffectiveTickerShow  bool                 `json:"effective_ticker_show"`
	EffectiveWeatherShow bool                 `json:"effective_weather_show"`
	TickerEpochUnix      int64                `json:"ticker_epoch_unix"`
	GlobalScale          float64              `json:"global_scale"`
	LowerThird           LowerThirdConfig     `json:"lower_third"`
	Ticker               TickerConfig         `json:"ticker"`
	Clock                ClockConfig          `json:"clock"`
	Weather              WeatherOverlayConfig `json:"weather"`
	EmergencyBanner      string               `json:"emergency_banner"`
	EmergencyActive      bool                 `json:"emergency_active"`
}

// OutputTarget defines a single simulcast broadcast destination (HLS, YouTube, Facebook, NDI, SDI, RTMP, SRT, UDP).
type OutputTarget struct {
	ID            string `json:"id" yaml:"id"`
	Name          string `json:"name" yaml:"name"`
	Type          string `json:"type" yaml:"type"` // hls | youtube | facebook | twitch | rtmp | ndi | sdi | srt | udp | null
	Enabled       bool   `json:"enabled" yaml:"enabled"`
	URL           string `json:"url" yaml:"url"`
	StreamKey     string `json:"stream_key,omitempty" yaml:"stream_key,omitempty"`
	BridgeURL     string `json:"bridge_url,omitempty" yaml:"bridge_url,omitempty"`
	DeviceID      string `json:"device_id,omitempty" yaml:"device_id,omitempty"`           // SDI/DeckLink device name or index
	VideoMode     string `json:"video_mode,omitempty" yaml:"video_mode,omitempty"`         // auto | 1080p25 | 1080p50 | 1080i50 | 1080p2997 | 1080p5994 | 720p50 | 2160p25
	AudioChannels int    `json:"audio_channels,omitempty" yaml:"audio_channels,omitempty"` // 2 (default) | 8
	PixelFormat   string `json:"pixel_format,omitempty" yaml:"pixel_format,omitempty"`     // uyvy422 (default) | v210 | bgra
	ReferenceMode string `json:"reference_mode,omitempty" yaml:"reference_mode,omitempty"` // internal | genlock | free_run
	KeyFillMode   string `json:"key_fill_mode,omitempty" yaml:"key_fill_mode,omitempty"`   // none | internal | external
}

// VideoProfile holds broadcast encoding resolution, framerate, bitrate, codec, hardware acceleration, and aspect handling.
type VideoProfile struct {
	Resolution    string `json:"resolution" yaml:"resolution"`
	FPS           int    `json:"fps" yaml:"fps"`
	FrameRateNum  int    `json:"frame_rate_num,omitempty" yaml:"frame_rate_num,omitempty"` // Optional rational FPS numerator (e.g., 30000 for 29.97)
	FrameRateDen  int    `json:"frame_rate_den,omitempty" yaml:"frame_rate_den,omitempty"` // Optional rational FPS denominator (e.g., 1001 for 29.97)
	ScanMode      string `json:"scan_mode,omitempty" yaml:"scan_mode,omitempty"`           // progressive (default) | interlaced
	VideoBitrate  string `json:"video_bitrate" yaml:"video_bitrate"`
	AudioBitrate  string `json:"audio_bitrate" yaml:"audio_bitrate"`
	Preset        string `json:"preset" yaml:"preset"`
	AspectMode    string `json:"aspect_mode" yaml:"aspect_mode"`       // fit | fill | stretch
	VideoCodec    string `json:"video_codec" yaml:"video_codec"`       // h264 | h265
	HardwareAccel string `json:"hardware_accel" yaml:"hardware_accel"` // auto | nvenc | qsv | amf | cpu
}

// SDIDeviceInfo describes a detected SDI or capture/playout hardware device.
type SDIDeviceInfo struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Backend      string   `json:"backend"` // "decklink" | "dshow" | "v4l2"
	CanInput     bool     `json:"can_input"`
	CanOutput    bool     `json:"can_output"`
	DuplexMode   string   `json:"duplex_mode,omitempty"` // "half" | "full"
	BusyInput    bool     `json:"busy_input,omitempty"`
	BusyOutput   bool     `json:"busy_output,omitempty"`
	SupportedModes []string `json:"supported_modes,omitempty"`
}

// SDISignalStatus describes the live status of an SDI input or output binding.
type SDISignalStatus struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Direction     string `json:"direction"` // "input" | "output"
	Device        string `json:"device"`
	Backend       string `json:"backend"`
	VideoMode     string `json:"video_mode,omitempty"`
	AudioChannels int    `json:"audio_channels,omitempty"`
	Active        bool   `json:"active"`
	SignalLocked  bool   `json:"signal_locked"`
	LastError     string `json:"last_error,omitempty"`
}

// AVSyncStatus exposes real-time audio/video synchronization telemetry for uncompressed outputs (NDI / SDI).
type AVSyncStatus struct {
	ID            string  `json:"id"`
	Name          string  `json:"name"`
	Type          string  `json:"type"` // "ndi" | "sdi" | "raw_hub"
	Active        bool    `json:"active"`
	ClockSource   string  `json:"clock_source"` // "stage2_pts" | "decklink_hw" | "bridge_mpegts"
	VideoFrames   int64   `json:"video_frames"`
	AudioChunks   int64   `json:"audio_chunks"`
	AudioSamples  int64   `json:"audio_samples"`
	DroppedFrames int64   `json:"dropped_frames"`
	DroppedAudio  int64   `json:"dropped_audio"`
	ActualFPS     float64 `json:"actual_fps"`
	AVDriftMs     int64   `json:"av_drift_ms"`
	LastVideoPTS  int64   `json:"last_video_pts_ms"`
	LastAudioPTS  int64   `json:"last_audio_pts_ms"`
	MaxVideoGapMs int64   `json:"max_video_gap_ms"`
	MaxAudioGapMs int64   `json:"max_audio_gap_ms"`
	QueuePct      float64 `json:"queue_pct"`
	State         string  `json:"state,omitempty"` // "AKICI" | "YAVAS" | "KOPUK"
}

// MediaCapabilities reports host FFmpeg / ingest tool / GPU encoder / NDI / SDI support.
type MediaCapabilities struct {
	FFmpegAvailable   bool            `json:"ffmpeg_available"`
	HasNDI            bool            `json:"has_ndi"`
	HasNDIRuntime     bool            `json:"has_ndi_runtime"`
	NDIRuntimePath    string          `json:"ndi_runtime_path,omitempty"`
	HasSDI            bool            `json:"has_sdi"`
	HasDeckLink       bool            `json:"has_decklink"`
	HasDeckLinkFFmpeg bool            `json:"has_decklink_ffmpeg"`
	HasDirectShow     bool            `json:"has_directshow"`
	DeckLinkPath      string          `json:"decklink_path,omitempty"`
	SDIDevices        []SDIDeviceInfo `json:"sdi_devices,omitempty"`
	HasYtDlp          bool            `json:"has_yt_dlp"`
	HasTeeMuxer       bool            `json:"has_tee_muxer"`
	Protocols         []string        `json:"protocols"`
	VideoEncoders     []string        `json:"video_encoders,omitempty"`
	PreferredH264     string          `json:"preferred_h264,omitempty"`
	PreferredH265      string          `json:"preferred_h265,omitempty"`
	HardwareDecode     bool            `json:"hardware_decode,omitempty"`
	HasReadrateCatchup bool            `json:"has_readrate_catchup,omitempty"`
	EngineBackend      string          `json:"engine_backend,omitempty"`
	ActiveEngine       string          `json:"active_engine,omitempty"`
	HasCasparCG        bool            `json:"has_casparcg"`
	CasparCGPath       string          `json:"casparcg_path,omitempty"`
	CasparCGVersion    string          `json:"casparcg_version,omitempty"`
}

// PSAMediaType distinguishes between full video/audio spots and lower-third PSAs per RTÜK rules.
type PSAMediaType string

const (
	PSAVideoAudio PSAMediaType = "video_audio" // Max 45s
	PSALowerThird PSAMediaType = "lower_third" // Max 10s
)

// PSACampaign defines an RTÜK public service announcement or priority broadcast rule.
type PSACampaign struct {
	ID                 string       `json:"id"`
	LawNo              int          `json:"law_no"`
	Institution        string       `json:"institution"`
	Title              string       `json:"title"`
	MediaType          PSAMediaType `json:"media_type"`
	SourcePath         string       `json:"source_path"`
	DownloadURL        string       `json:"download_url,omitempty"`
	DecisionDate       string       `json:"decision_date,omitempty"`
	SHA256             string       `json:"sha256,omitempty"`
	Status             string       `json:"status,omitempty"` // "approved" | "pending_review" | "rejected" | "expired"
	Verified           bool         `json:"verified"`
	FFprobeInfo        string       `json:"ffprobe_info,omitempty"`
	LowerThirdText     string       `json:"lower_third_text,omitempty"`
	DurationSec        int          `json:"duration_sec"`
	StartDate          time.Time    `json:"start_date"`
	EndDate            time.Time    `json:"end_date"`
	TargetChannels     []string     `json:"target_channels"`
	TargetCategories   []string     `json:"target_categories"`
	MonthlyQuotaSec    int          `json:"monthly_quota_sec"`
	PrimeTimeQuotaSec  int          `json:"prime_time_quota_sec"`
	PlayedTotalSec     int          `json:"played_total_sec"`
	PlayedPrimeTimeSec int          `json:"played_prime_time_sec"`
	MinIntervalMinutes int          `json:"min_interval_minutes"`
	Priority           int          `json:"priority"`
	Active             bool         `json:"active"`
	LastPlayedAt       *time.Time   `json:"last_played_at,omitempty"`
}

// WeatherData holds meteorological state for overlay rendering and API exposure.
type WeatherData struct {
	City          string    `json:"city"`
	District      string    `json:"district,omitempty"`
	Latitude      float64   `json:"latitude"`
	Longitude     float64   `json:"longitude"`
	TempC         float64   `json:"temp_c"`
	FeelsLikeC    float64   `json:"feels_like_c"`
	Condition     string    `json:"condition"`
	ConditionCode int       `json:"condition_code"`
	IconKey       string    `json:"icon_key"`
	Humidity      int       `json:"humidity"`
	WindKmh       float64   `json:"wind_kmh"`
	UpdatedAt     time.Time `json:"updated_at"`
	Source        string    `json:"source"`
	IsStale       bool      `json:"is_stale"`
}

// AsRunEntry is an immutable audit record of aired broadcast content.
type AsRunEntry struct {
	ID                string      `json:"id"`
	ItemID            string      `json:"item_id"`
	Title             string      `json:"title"`
	MediaType         MediaType   `json:"media_type"`
	Category          string      `json:"category"`
	Source            string      `json:"source"`
	ScheduledStart    *time.Time  `json:"scheduled_start,omitempty"`
	ActualStart       time.Time   `json:"actual_start"`
	ActualEnd         time.Time   `json:"actual_end"`
	PlannedDurationSec float64    `json:"planned_duration_sec"`
	ActualDurationSec  float64    `json:"actual_duration_sec"`
	Status            AsRunStatus `json:"status"`
	Notes             string      `json:"notes,omitempty"`
}

// MediaEngineHealth reports FFmpeg subprocess status and diagnostics.
type MediaEngineHealth struct {
	Running          bool              `json:"running"`
	PID              int               `json:"pid"`
	EngineBackend    string            `json:"engine_backend,omitempty"`
	PipelineMode     string            `json:"pipeline_mode,omitempty"`
	MasterPID        int               `json:"master_pid,omitempty"`
	FeederPID        int               `json:"feeder_pid,omitempty"`
	OutputMode       string            `json:"output_mode"`
	OutputTarget     string            `json:"output_target"`
	OverlaysBurnedIn bool              `json:"overlays_burned_in"`
	ActiveOutputs    []OutputTarget    `json:"active_outputs"`
	VideoProfile     VideoProfile      `json:"video_profile"`
	Capabilities     MediaCapabilities `json:"capabilities"`
	SyncStatuses     []AVSyncStatus    `json:"sync_statuses,omitempty"`
	Warnings         []string          `json:"warnings,omitempty"`
	LastCommand      string            `json:"last_command"`
	LastError        string            `json:"last_error,omitempty"`
	RestartCount     int               `json:"restart_count"`
	FailoverCount    int               `json:"failover_count"`
	LastStartedAt    time.Time         `json:"last_started_at,omitempty"`
	RecentStderr     []string          `json:"recent_stderr"`
}

// PlayoutPolicy controls station automation rules: looping, gap-filling, PSA breaks, filler weather, and freeze watchdog.
type PlayoutPolicy struct {
	PlaylistLoopEnabled         bool    `json:"playlist_loop_enabled"`
	EndOfListMode               string  `json:"end_of_list_mode"` // "filler" | "stop" | "next_block"
	FillGapsWithFiller          bool    `json:"fill_gaps_with_filler"`
	InterruptLongProgramsForPSA bool    `json:"interrupt_long_programs_for_psa"`
	LongProgramMinSec           float64 `json:"long_program_min_sec"`
	PSAIntervalMin              int     `json:"psa_interval_min"`
	ShowWeatherOnFiller         bool    `json:"show_weather_on_filler"`
	StallTimeoutSec             int     `json:"stall_timeout_sec"`
	AutoBuild24hOnStart         bool    `json:"auto_build_24h_on_start"`
}

// LibraryItem represents a verified media asset in the station catalog (local scan, URL, or uploaded file).
type LibraryItem struct {
	ID           string     `json:"id"`
	Title        string     `json:"title"`
	Source       string     `json:"source"`
	IngestMode   string     `json:"ingest_mode"` // "folder_scan" | "url" | "upload"
	FolderRoot   string     `json:"folder_root,omitempty"`
	MediaType    MediaType  `json:"media_type"`
	Category     string     `json:"category"`
	SeriesName   string     `json:"series_name,omitempty"`
	Season       int        `json:"season,omitempty"`
	Episode      int        `json:"episode,omitempty"`
	DurationSec  float64    `json:"duration_sec"`
	Resolution   string     `json:"resolution,omitempty"`
	VideoCodec   string     `json:"video_codec,omitempty"`
	AudioCodec   string     `json:"audio_codec,omitempty"`
	HasAudio     bool       `json:"has_audio"`
	FFprobeInfo  string     `json:"ffprobe_info,omitempty"`
	Health       string     `json:"health"` // "healthy" | "corrupt"
	HealthError  string     `json:"health_error,omitempty"`
	PlayCount    int        `json:"play_count"`
	CycleRound   int        `json:"cycle_round"`
	LastPlayedAt *time.Time `json:"last_played_at,omitempty"`
	AITagged     bool       `json:"ai_tagged"`
	AITags       []string   `json:"ai_tags,omitempty"`
	AISynopsis   string     `json:"ai_synopsis,omitempty"`
	RtukRating   string     `json:"rtuk_rating,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// LibraryFolder defines a configured local watch/scan directory mapped to a broadcast category.
type LibraryFolder struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	Path             string     `json:"path"`
	DefaultMediaType MediaType  `json:"default_media_type"`
	DefaultCategory  string     `json:"default_category"`
	Recursive        bool       `json:"recursive"`
	Enabled          bool       `json:"enabled"`
	LastScannedAt    *time.Time `json:"last_scanned_at,omitempty"`
	ItemCount        int        `json:"item_count"`
	CorruptCount     int        `json:"corrupt_count"`
}

// LibraryScanProgress tracks live local folder scanning + FFprobe verification progress.
type LibraryScanProgress struct {
	Running    bool       `json:"running"`
	FolderPath string     `json:"folder_path,omitempty"`
	Scanned    int        `json:"scanned"`
	Total      int        `json:"total"`
	Added      int        `json:"added"`
	Updated    int        `json:"updated"`
	Corrupt    int        `json:"corrupt"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Error      string     `json:"error,omitempty"`
}

// PlayoutSnapshot is the complete real-time state pushed to API clients and WebSocket consumers.
type PlayoutSnapshot struct {
	ChannelName         string            `json:"channel_name"`
	ServerTime          time.Time         `json:"server_time"`
	State               PlaybackState     `json:"state"`
	CurrentIndex        int               `json:"current_index"`
	CurrentItem         *PlaylistItem     `json:"current_item,omitempty"`
	NextItem            *PlaylistItem     `json:"next_item,omitempty"`
	ElapsedSec          float64           `json:"elapsed_sec"`
	RemainingSec        float64           `json:"remaining_sec"`
	FailoverActive      bool              `json:"failover_active"`
	FailoverReason      string            `json:"failover_reason,omitempty"`
	Playlist            []PlaylistItem    `json:"playlist"`
	Overlays            OverlayConfig     `json:"overlays"`
	Policy              PlayoutPolicy     `json:"policy"`
	Weather             *WeatherData      `json:"weather,omitempty"`
	WeatherCities       []WeatherData     `json:"weather_cities,omitempty"`
	MediaHealth         MediaEngineHealth `json:"media_health"`
	VideoProfile        VideoProfile      `json:"video_profile"`
	Outputs             []OutputTarget    `json:"outputs"`
	ActivePSACount      int               `json:"active_psa_count"`
	LibraryCount        int               `json:"library_count"`
	HealthyLibraryCount int               `json:"healthy_library_count"`
	CorruptLibraryCount int               `json:"corrupt_library_count"`
	RecentAsRun         []AsRunEntry      `json:"recent_asrun"`
}

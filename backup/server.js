import express from 'express';
import { GoogleGenAI } from '@google/genai';
import fs from 'fs';
import path from 'path';
import { fileURLToPath } from 'url';

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

const app = express();
const PORT = 3000;

app.use(express.json());
app.use(express.static('public'));

// Load environment variables from local env or dev env json if available
let apiKey = process.env.GEMINI_API_KEY;
if (!apiKey) {
  try {
    const devEnvPath = path.join(__dirname, '..', '.dev.env.json');
    if (fs.existsSync(devEnvPath)) {
      const devEnv = JSON.parse(fs.readFileSync(devEnvPath, 'utf8'));
      apiKey = devEnv.GEMINI_API_KEY;
    }
  } catch (err) {
    console.error('Error reading dev.env.json:', err);
  }
}

// Initialize Gemini SDK
let ai = null;
if (apiKey) {
  try {
    ai = new GoogleGenAI({
      apiKey: apiKey,
      httpOptions: {
        headers: {
          'User-Agent': 'aistudio-build',
        }
      }
    });
    console.log('Gemini API initialized successfully.');
  } catch (err) {
    console.error('Failed to initialize Gemini API:', err);
  }
} else {
  console.log('No GEMINI_API_KEY found, running in offline mode.');
}

// Playout State
let isPlaying = true;
let currentItemIndex = 0;
let playbackPositionMs = 45000; // start 45 seconds in
let localPgmVolumeMuted = false;
let isNdiEnabled = true;
let isCgEnabled = true;

// Sample Playlist (matching Models/PlaylistItem.cs)
let playlist = [
  {
    id: 1,
    title: "Diriliş Ertuğrul - Bölüm 12",
    path: "C:\\Yayinlar\\Diziler\\dirilis_s01e12.mp4",
    duration: 5040000, // 1h 24m
    category: "Dizi",
    rtukRating: "7+",
    rtukViolence: true,
    rtukSexuality: false,
    rtukNegative: false,
    isRtukSpot: false,
    hasLogo: true,
    isLocked: false
  },
  {
    id: 2,
    title: "RTÜK Kamu Spotu - Sağlıklı Yaşam",
    path: "C:\\Yayinlar\\KamuSpotu\\saglikli_yasam_2026.mp4",
    duration: 45000, // 45s
    category: "Spot",
    rtukRating: "Genel",
    rtukViolence: false,
    rtukSexuality: false,
    rtukNegative: false,
    isRtukSpot: true,
    hasLogo: false,
    isLocked: true
  },
  {
    id: 3,
    title: "Doğa Belgeseli - Kaçkar Dağları",
    path: "C:\\Yayinlar\\Belgeseller\\kackarlar_hd.mp4",
    duration: 2700000, // 45m
    category: "Belgesel",
    rtukRating: "Genel",
    rtukViolence: false,
    rtukSexuality: false,
    rtukNegative: false,
    isRtukSpot: false,
    hasLogo: true,
    isLocked: false
  },
  {
    id: 4,
    title: "Akşam Haberleri - Canlı Yayın Sinyali",
    path: "rtmp://10.0.0.50/live/haber",
    duration: 3600000, // 1h
    category: "CANLI",
    rtukRating: "Genel",
    rtukViolence: false,
    rtukSexuality: false,
    rtukNegative: false,
    isRtukSpot: false,
    hasLogo: true,
    isLocked: false
  },
  {
    id: 5,
    title: "Organik Çay Reklam Kuşağı",
    path: "C:\\Yayinlar\\Reklam\\cay_tanitimi.mp4",
    duration: 30000, // 30s
    category: "Reklam",
    rtukRating: "Genel",
    rtukViolence: false,
    rtukSexuality: false,
    rtukNegative: false,
    isRtukSpot: false,
    hasLogo: false,
    isLocked: false
  }
];

// Playout Logs
let logs = [
  { time: new Date(Date.now() - 3600000).toISOString(), type: "SYSTEM", message: "BioPlayout Engine v8.0 starting up..." },
  { time: new Date(Date.now() - 3550000).toISOString(), type: "SYSTEM", message: "NDI 6 Wrapper Initialized. Processing.NDI.Lib loaded." },
  { time: new Date(Date.now() - 3500000).toISOString(), type: "SQLITE", message: "DatabaseService: SQLite connected and authenticated." },
  { time: new Date(Date.now() - 3400000).toISOString(), type: "VLC", message: "VLC Player Core loaded successfully." },
  { time: new Date(Date.now() - 1200000).toISOString(), type: "PLAYOUT", message: "Started Playback of: Diriliş Ertuğrul - Bölüm 12" },
  { time: new Date(Date.now() - 600000).toISOString(), type: "NDI", message: "NDI stream sending at 1920x1080@25fps." },
  { time: new Date(Date.now() - 30000).toISOString(), type: "WEATHER", message: "WeatherImageService: Synced Ankara, Istanbul, Izmir SVGs." }
];

function addLog(type, message) {
  logs.unshift({
    time: new Date().toISOString(),
    type,
    message
  });
  if (logs.length > 100) logs.pop();
}

// Tick simulated playback position every second
setInterval(() => {
  if (isPlaying && playlist.length > 0) {
    const current = playlist[currentItemIndex];
    playbackPositionMs += 1000;
    if (playbackPositionMs >= current.duration) {
      addLog("PLAYOUT", `Finished playback of: ${current.title}`);
      playbackPositionMs = 0;
      currentItemIndex = (currentItemIndex + 1) % playlist.length;
      addLog("PLAYOUT", `Automatically switching to next item: ${playlist[currentItemIndex].title}`);
    }
  }
}, 1000);

// API Endpoints
app.get('/api/status', (req, res) => {
  // Simulate active health counters (matching MainForm.Health.cs logic)
  const cpu = Math.max(1.5, Math.min(98, 5 + Math.random() * 15 + (isPlaying ? 8 : 0)));
  const ram = 320 + Math.random() * 45;
  const disk = 124.5 - (Math.random() * 0.1);
  
  res.json({
    playback: {
      isPlaying,
      currentItemIndex,
      playbackPositionMs,
      currentItem: playlist[currentItemIndex] || null,
      localPgmVolumeMuted,
      isNdiEnabled,
      isCgEnabled
    },
    health: {
      cpu: cpu.toFixed(1) + "%",
      ram: ram.toFixed(1) + " MB",
      disk: disk.toFixed(1) + " GB Boş",
      vlc: isPlaying ? "YAYINDA" : "HAZIR",
      ndi: isNdiEnabled ? "AKTİF" : "PASİF",
      cg: isCgEnabled ? "AKTİF" : "PASİF",
      nextMedia: (currentItemIndex + 1 < playlist.length) ? "TAMAM" : "YOK",
      audio: localPgmVolumeMuted ? "SESSİZ" : "NORMAL",
      network: "BAĞLI"
    },
    playlist
  });
});

app.get('/api/logs', (req, res) => {
  res.json(logs);
});

// Control commands
app.post('/api/control', (req, res) => {
  const { action, value } = req.body;
  addLog("CONTROL", `Remote action received: ${action} (${value !== undefined ? value : ''})`);

  switch (action) {
    case 'play':
      isPlaying = true;
      addLog("PLAYOUT", "Playback resumed.");
      break;
    case 'pause':
      isPlaying = false;
      addLog("PLAYOUT", "Playback paused.");
      break;
    case 'stop':
      isPlaying = false;
      playbackPositionMs = 0;
      addLog("PLAYOUT", "Playback stopped and rewound.");
      break;
    case 'next':
      if (playlist.length > 0) {
        playbackPositionMs = 0;
        currentItemIndex = (currentItemIndex + 1) % playlist.length;
        addLog("PLAYOUT", `Skipped to next item: ${playlist[currentItemIndex].title}`);
      }
      break;
    case 'prev':
      if (playlist.length > 0) {
        playbackPositionMs = 0;
        currentItemIndex = (currentItemIndex - 1 + playlist.length) % playlist.length;
        addLog("PLAYOUT", `Returned to previous item: ${playlist[currentItemIndex].title}`);
      }
      break;
    case 'toggleMute':
      localPgmVolumeMuted = !localPgmVolumeMuted;
      addLog("AUDIO", `Audio output ${localPgmVolumeMuted ? 'MUTED' : 'UNMUTED'}.`);
      break;
    case 'toggleNdi':
      isNdiEnabled = !isNdiEnabled;
      addLog("NDI", `NDI Broadcast Output ${isNdiEnabled ? 'ENABLED' : 'DISABLED'}.`);
      break;
    case 'toggleCg':
      isCgEnabled = !isCgEnabled;
      addLog("CG", `Overlay Graphic Engine ${isCgEnabled ? 'ENABLED' : 'DISABLED'}.`);
      break;
    case 'setIndex':
      if (value >= 0 && value < playlist.length) {
        currentItemIndex = value;
        playbackPositionMs = 0;
        addLog("PLAYOUT", `Manually selected: ${playlist[currentItemIndex].title}`);
      }
      break;
    case 'addSpot':
      // Trigger instant RTÜK spot enjection
      const spotItem = {
        id: Date.now(),
        title: "RTÜK Zorunlu Kamu Sinyali",
        path: "C:\\Yayinlar\\KamuSpotu\\zorunlu_spot.mp4",
        duration: 30000,
        category: "Spot",
        rtukRating: "Sınırsız",
        rtukViolence: false,
        rtukSexuality: false,
        rtukNegative: false,
        isRtukSpot: true,
        hasLogo: false,
        isLocked: true
      };
      playlist.splice(currentItemIndex + 1, 0, spotItem);
      addLog("PLANNER", "RTÜK Spot scheduling rule triggered: Injected spot into playout schedule.");
      break;
  }
  res.json({ success: true });
});

// Manage playlist items
app.post('/api/playlist', (req, res) => {
  const { action, item, id } = req.body;
  if (action === 'add') {
    const newItem = {
      id: Date.now(),
      title: item.title || "Yeni Medya",
      path: item.path || "C:\\Yayinlar\\Video.mp4",
      duration: parseInt(item.durationSeconds || 60) * 1000,
      category: item.category || "Genel",
      rtukRating: item.rtukRating || "Genel",
      rtukViolence: !!item.rtukViolence,
      rtukSexuality: !!item.rtukSexuality,
      rtukNegative: !!item.rtukNegative,
      isRtukSpot: item.category === "Spot",
      hasLogo: true,
      isLocked: false
    };
    playlist.push(newItem);
    addLog("PLAYLIST", `Added item to playlist: ${newItem.title}`);
  } else if (action === 'delete') {
    playlist = playlist.filter(i => i.id !== id);
    addLog("PLAYLIST", `Deleted playlist item index/ID: ${id}`);
    if (currentItemIndex >= playlist.length) {
      currentItemIndex = 0;
      playbackPositionMs = 0;
    }
  }
  res.json({ success: true, playlist });
});

// AI Chatbot with Gemini
app.post('/api/gemini/chat', async (req, res) => {
  const { prompt } = req.body;
  if (!prompt) {
    return res.status(400).json({ error: "Prompt is required." });
  }

  if (!ai) {
    return res.json({
      reply: "Gemini API offline modunda çalışıyor. Lütfen **Settings > Secrets** bölümünden geçerli bir `GEMINI_API_KEY` tanımlayınız.\n\nAncak yerel bir akıllı asistan olarak yardımcı olabilirim! BioPlayout v8.0, RTÜK akıllı işaretleri, NDI 6 ve SkiaSharp CG katmanlama modüllerini barındıran üst düzey bir Windows Forms yayımcılık sistemidir."
    });
  }

  try {
    const systemPrompt = `You are the BioPlayout v8.0 AI Co-Pilot & Playout Assistant.
You have details about the active playout state and C# code architecture.
State info:
- Active Playlist: ${JSON.stringify(playlist)}
- Active Playing index: ${currentItemIndex}
- System Architecture: WinForms C# .NET 8, LibVLCSharp core, SkiaSharp CG overlay, Processing.NDI wrapper, SQLite DatabaseService.
Respond in clear, professional, friendly Turkish (as the user is Turkish). Support them in designing schedules, diagnosing RTÜK spot compliance, generating logs templates, or explaining performance solutions like zero-allocation double buffering.`;

    const response = await ai.models.generateContent({
      model: "gemini-3.5-flash",
      contents: prompt,
      config: {
        systemInstruction: systemPrompt
      }
    });

    res.json({ reply: response.text });
  } catch (err) {
    console.error('Gemini call failed:', err);
    res.json({
      reply: "Özür dilerim, Gemini API çağrısı sırasında bir hata oluştu: " + err.message
    });
  }
});

app.listen(PORT, '0.0.0.0', () => {
  console.log(`BioPlayout Web Dashboard running on http://localhost:${PORT}`);
});

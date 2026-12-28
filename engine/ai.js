import crypto from 'node:crypto';
import { GoogleGenAI } from '@google/genai';

const ALLOWED_TYPES = new Set([
  'program', 'film', 'series', 'documentary', 'news', 'bumper', 'ad', 'psa', 'live', 'filler', 'emergency',
]);

function normalizeMediaType(s) {
  const l = String(s || '').trim().toLowerCase();
  if (ALLOWED_TYPES.has(l)) return l;
  if (l === 'dizi') return 'series';
  if (l === 'belgesel') return 'documentary';
  if (l === 'haber') return 'news';
  if (l === 'reklam') return 'ad';
  if (l === 'dolgu') return 'filler';
  if (l === 'jenerik') return 'bumper';
  return 'program';
}

function defaultDaypartTemplate(now = new Date()) {
  const slots = [];
  for (let h = 0; h < 24; h += 1) {
    const hr = (now.getHours() + h) % 24;
    if (hr >= 7 && hr < 10) slots.push('news', 'documentary');
    else if (hr >= 10 && hr < 14) slots.push('documentary', 'series');
    else if (hr >= 14 && hr < 18) slots.push('film', 'series');
    else if (hr >= 18 && hr < 20) slots.push('news');
    else if (hr >= 20 && hr < 24) slots.push('film', 'series');
    else slots.push('documentary', 'film');
  }
  return slots;
}

export class AIService {
  hasApiKey() {
    return Boolean(String(process.env.GEMINI_API_KEY || '').trim());
  }

  _client() {
    const apiKey = String(process.env.GEMINI_API_KEY || '').trim();
    if (!apiKey) {
      throw new Error('GEMINI_API_KEY tanımlı değil; AI özelliği için sunucu ortamında API anahtarı gerekir');
    }
    return new GoogleGenAI({
      apiKey,
      httpOptions: { headers: { 'User-Agent': 'aistudio-build' } },
    });
  }

  async classifyLibraryItems(lib, itemIds = []) {
    const all = lib.list();
    const wanted = new Set(Array.isArray(itemIds) ? itemIds : []);
    const targets = [];
    for (const it of all) {
      if (wanted.size > 0 && !wanted.has(it.id)) continue;
      if (wanted.size === 0 && it.ai_tagged) continue;
      targets.push({
        id: it.id,
        title: it.title,
        source: it.source,
        duration_sec: it.duration_sec,
        current_type: it.media_type,
      });
      if (targets.length >= 40) break;
    }
    if (!targets.length) return 0;

    const ai = this._client();
    const prompt =
      'Aşağıdaki TV istasyonu medya dosyalarını analiz et ve her biri için doğru TV yayın kategorisini belirle. ' +
      'Geçerli media_type değerleri: film, series, documentary, news, filler, bumper, ad, psa, live, program. ' +
      'Dizi ise series_name, season ve episode çıkar. Kısa Türkçe özet (ai_synopsis) ve RTÜK yaş işareti (Genel İzleyici, 7+, 13+, 18+) belirle.\n' +
      `Medya listesi:\n${JSON.stringify(targets)}`;

    const schema = {
      type: 'array',
      items: {
        type: 'object',
        properties: {
          id: { type: 'string' },
          media_type: { type: 'string' },
          category: { type: 'string' },
          series_name: { type: 'string' },
          season: { type: 'integer' },
          episode: { type: 'integer' },
          rtuk_rating: { type: 'string' },
          ai_synopsis: { type: 'string' },
          ai_tags: { type: 'array', items: { type: 'string' } },
        },
        required: ['id', 'media_type', 'category'],
      },
    };

    const interaction = await ai.interactions.create({
      model: 'gemini-helium',
      input: prompt,
      response_format: {
        type: 'text',
        mime_type: 'application/json',
        schema,
      },
      store: false,
    });

    const raw = String(interaction?.output_text || '[]').trim();
    const results = JSON.parse(raw);
    let updated = 0;
    for (const r of Array.isArray(results) ? results : []) {
      if (lib.applyAIClassification(r.id, {
        media_type: normalizeMediaType(r.media_type),
        category: r.category,
        series_name: r.series_name,
        season: r.season,
        episode: r.episode,
        rtuk_rating: r.rtuk_rating,
        ai_synopsis: r.ai_synopsis,
        ai_tags: r.ai_tags,
      })) {
        updated += 1;
      }
    }
    return updated;
  }

  async _suggestDaypartOrder(now, healthy) {
    const counts = {};
    for (const it of healthy) counts[it.media_type] = (counts[it.media_type] || 0) + 1;
    const hh = String(now.getHours()).padStart(2, '0');
    const mm = String(now.getMinutes()).padStart(2, '0');

    const ai = this._client();
    const prompt =
      `Şu an saat ${hh}:${mm}. Önümüzdeki 24 saatlik TV yayın kuşağı için içerik türlerinden oluşan bir yayın sırası dizisi oluştur (yaklaşık 18-24 blok). ` +
      `Kütüphane adetleri: ${JSON.stringify(counts)}. ` +
      'Geçerli türler: news, documentary, series, film, program. Sadece kütüphanede mevcut türleri kullan.';

    const interaction = await ai.interactions.create({
      model: 'gemini-helium',
      input: prompt,
      response_format: {
        type: 'text',
        mime_type: 'application/json',
        schema: { type: 'array', items: { type: 'string' } },
      },
      store: false,
    });

    const arr = JSON.parse(String(interaction?.output_text || '[]').trim());
    return (Array.isArray(arr) ? arr : []).map(normalizeMediaType).filter(Boolean);
  }

  async build24HourSchedule(lib, { now = new Date(), useAI = true, policy = {}, psaCampaigns = [] } = {}) {
    const healthy = lib.list().filter((i) => i.health !== 'corrupt');
    if (!healthy.length) {
      throw new Error('Kütüphanede sağlıklı yayın içeriği bulunamadı; önce dosya yükleyin, klasör tarayın veya URL ekleyin');
    }

    let daypartOrder = defaultDaypartTemplate(now);
    let sourceLabel = 'Kural Tabanlı 24 Saat TV Planlayıcı';

    if (useAI) {
      const aiSlots = await this._suggestDaypartOrder(now, healthy);
      if (aiSlots.length > 0) {
        daypartOrder = aiSlots;
        sourceLabel = 'Gemini AI 24 Saat TV Yayın Akışı';
      }
    }

    const byType = new Map();
    for (const it of healthy) {
      if (!byType.has(it.media_type)) byType.set(it.media_type, []);
      byType.get(it.media_type).push(it);
    }
    const cursors = new Map();
    const pickByType = (t) => {
      const arr = byType.get(t) || byType.get('program') || byType.get('filler') || healthy;
      const idx = cursors.get(t) || 0;
      cursors.set(t, (idx + 1) % arr.length);
      return arr[idx];
    };

    const targetEndMs = now.getTime() + 24 * 3600 * 1000;
    let curMs = now.getTime();
    let slotIdx = 0;
    const schedule = [];
    const bumpers = healthy.filter((i) => i.media_type === 'bumper');
    const psaSpots = (psaCampaigns || []).filter((c) => c.active && c.media_type === 'video_audio' && c.source_path);

    while (curMs < targetEndMs && schedule.length < 300) {
      const wantedType = daypartOrder[slotIdx % daypartOrder.length];
      slotIdx += 1;
      const src = pickByType(wantedType);
      const dur = Math.max(10, Number(src.duration_sec) || 60);
      schedule.push({
        id: `pl-${crypto.randomUUID().slice(0, 8)}`,
        title: src.title,
        source: src.source,
        media_type: src.media_type,
        category: src.category || 'Program',
        duration_sec: dur,
        in_ms: 0,
        out_ms: 0,
        schedule_mode: 'sequential',
        library_item_id: src.id,
        rtuk_rating: src.rtuk_rating || '',
      });
      curMs += dur * 1000;

      if (bumpers.length && schedule.length % 4 === 0) {
        const b = bumpers[schedule.length % bumpers.length];
        schedule.push({
          id: `pl-${crypto.randomUUID().slice(0, 8)}`,
          title: b.title,
          source: b.source,
          media_type: 'bumper',
          category: 'Jenerik',
          duration_sec: Math.max(5, Number(b.duration_sec) || 10),
          in_ms: 0,
          out_ms: 0,
          schedule_mode: 'sequential',
          library_item_id: b.id,
        });
        curMs += Math.max(5, Number(b.duration_sec) || 10) * 1000;
      }

      if (psaSpots.length && schedule.length % 6 === 0) {
        const p = psaSpots[schedule.length % psaSpots.length];
        schedule.push({
          id: `pl-${crypto.randomUUID().slice(0, 8)}`,
          title: `[RTÜK ${p.law_no}] ${p.title}`,
          source: p.source_path,
          media_type: 'psa',
          category: 'Kamu Spotu',
          duration_sec: Math.max(5, Number(p.duration_sec) || 30),
          in_ms: 0,
          out_ms: 0,
          schedule_mode: 'sequential',
          psa_campaign_id: p.id,
        });
        curMs += Math.max(5, Number(p.duration_sec) || 30) * 1000;
      }
    }

    return { items: schedule, sourceLabel };
  }
}

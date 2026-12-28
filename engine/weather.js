import { readJsonSync, writeJsonAtomicSync } from './config.js';

export const TURKEY_PROVINCES = [
  { city: 'Adana', latitude: 37.0, longitude: 35.3213, districts: [{ name: 'Seyhan', latitude: 36.9914, longitude: 35.3308 }, { name: 'Çukurova', latitude: 37.0496, longitude: 35.2581 }, { name: 'Yüreğir', latitude: 36.9854, longitude: 35.3742 }] },
  { city: 'Adıyaman', latitude: 37.7648, longitude: 38.2786, districts: [{ name: 'Merkez', latitude: 37.7648, longitude: 38.2786 }, { name: 'Kahta', latitude: 37.7819, longitude: 38.6217 }] },
  { city: 'Afyonkarahisar', latitude: 38.7507, longitude: 30.5567, districts: [{ name: 'Merkez', latitude: 38.7507, longitude: 30.5567 }, { name: 'Sandıklı', latitude: 38.4647, longitude: 30.2703 }] },
  { city: 'Ağrı', latitude: 39.7191, longitude: 43.0503, districts: [{ name: 'Merkez', latitude: 39.7191, longitude: 43.0503 }, { name: 'Doğubayazıt', latitude: 39.5469, longitude: 44.0842 }] },
  { city: 'Aksaray', latitude: 38.3687, longitude: 34.037, districts: [{ name: 'Merkez', latitude: 38.3687, longitude: 34.037 }] },
  { city: 'Amasya', latitude: 40.6499, longitude: 35.8353, districts: [{ name: 'Merkez', latitude: 40.6499, longitude: 35.8353 }, { name: 'Merzifon', latitude: 40.8736, longitude: 35.4619 }] },
  { city: 'Ankara', latitude: 39.9334, longitude: 32.8597, districts: [{ name: 'Çankaya', latitude: 39.9179, longitude: 32.8627 }, { name: 'Keçiören', latitude: 39.985, longitude: 32.8636 }, { name: 'Yenimahalle', latitude: 39.9647, longitude: 32.8111 }, { name: 'Mamak', latitude: 39.9278, longitude: 32.9183 }, { name: 'Etimesgut', latitude: 39.9461, longitude: 32.6772 }] },
  { city: 'Antalya', latitude: 36.8969, longitude: 30.7133, districts: [{ name: 'Muratpaşa', latitude: 36.8841, longitude: 30.7056 }, { name: 'Konyaaltı', latitude: 36.8772, longitude: 30.6308 }, { name: 'Alanya', latitude: 36.5438, longitude: 31.9998 }, { name: 'Manavgat', latitude: 36.7867, longitude: 31.4431 }] },
  { city: 'Ardahan', latitude: 41.1105, longitude: 42.7022, districts: [{ name: 'Merkez', latitude: 41.1105, longitude: 42.7022 }] },
  { city: 'Artvin', latitude: 41.1828, longitude: 41.8183, districts: [{ name: 'Merkez', latitude: 41.1828, longitude: 41.8183 }, { name: 'Hopa', latitude: 41.3917, longitude: 41.4189 }] },
  { city: 'Aydın', latitude: 37.856, longitude: 27.8416, districts: [{ name: 'Efeler', latitude: 37.8444, longitude: 27.8458 }, { name: 'Kuşadası', latitude: 37.8579, longitude: 27.261 }, { name: 'Nazilli', latitude: 37.9125, longitude: 28.3206 }] },
  { city: 'Balıkesir', latitude: 39.6484, longitude: 27.8826, districts: [{ name: 'Altıeylül', latitude: 39.6422, longitude: 27.8828 }, { name: 'Bandırma', latitude: 40.3522, longitude: 27.9767 }, { name: 'Edremit', latitude: 39.5961, longitude: 27.0244 }] },
  { city: 'Bartın', latitude: 41.6344, longitude: 32.3375, districts: [{ name: 'Merkez', latitude: 41.6344, longitude: 32.3375 }, { name: 'Amasra', latitude: 41.7464, longitude: 32.3861 }] },
  { city: 'Batman', latitude: 37.8812, longitude: 41.1351, districts: [{ name: 'Merkez', latitude: 37.8812, longitude: 41.1351 }] },
  { city: 'Bayburt', latitude: 40.2552, longitude: 40.2249, districts: [{ name: 'Merkez', latitude: 40.2552, longitude: 40.2249 }] },
  { city: 'Bilecik', latitude: 40.1501, longitude: 29.9831, districts: [{ name: 'Merkez', latitude: 40.1501, longitude: 29.9831 }, { name: 'Bozüyük', latitude: 39.9078, longitude: 30.0367 }] },
  { city: 'Bingöl', latitude: 38.8855, longitude: 40.4966, districts: [{ name: 'Merkez', latitude: 38.8855, longitude: 40.4966 }] },
  { city: 'Bitlis', latitude: 38.4006, longitude: 42.1095, districts: [{ name: 'Merkez', latitude: 38.4006, longitude: 42.1095 }, { name: 'Tatvan', latitude: 38.5008, longitude: 42.2817 }] },
  { city: 'Bolu', latitude: 40.7392, longitude: 31.6089, districts: [{ name: 'Merkez', latitude: 40.7392, longitude: 31.6089 }] },
  { city: 'Burdur', latitude: 37.7203, longitude: 30.2908, districts: [{ name: 'Merkez', latitude: 37.7203, longitude: 30.2908 }] },
  { city: 'Bursa', latitude: 40.1885, longitude: 29.061, districts: [{ name: 'Osmangazi', latitude: 40.1833, longitude: 29.06 }, { name: 'Nilüfer', latitude: 40.2119, longitude: 28.9839 }, { name: 'Yıldırım', latitude: 40.1856, longitude: 29.1061 }, { name: 'İnegöl', latitude: 40.0781, longitude: 29.5133 }] },
  { city: 'Çanakkale', latitude: 40.1553, longitude: 26.4142, districts: [{ name: 'Merkez', latitude: 40.1553, longitude: 26.4142 }, { name: 'Biga', latitude: 40.2281, longitude: 27.2422 }, { name: 'Gelibolu', latitude: 40.4103, longitude: 26.6708 }] },
  { city: 'Çankırı', latitude: 40.6013, longitude: 33.6134, districts: [{ name: 'Merkez', latitude: 40.6013, longitude: 33.6134 }] },
  { city: 'Çorum', latitude: 40.5506, longitude: 34.9556, districts: [{ name: 'Merkez', latitude: 40.5506, longitude: 34.9556 }] },
  { city: 'Denizli', latitude: 37.7765, longitude: 29.0864, districts: [{ name: 'Pamukkale', latitude: 37.8108, longitude: 29.1156 }, { name: 'Merkezefendi', latitude: 37.7783, longitude: 29.0706 }] },
  { city: 'Diyarbakır', latitude: 37.9144, longitude: 40.2306, districts: [{ name: 'Bağlar', latitude: 37.9089, longitude: 40.2094 }, { name: 'Kayapınar', latitude: 37.9347, longitude: 40.1819 }, { name: 'Yenişehir', latitude: 37.925, longitude: 40.225 }] },
  { city: 'Düzce', latitude: 40.8438, longitude: 31.1565, districts: [{ name: 'Merkez', latitude: 40.8438, longitude: 31.1565 }, { name: 'Akçakoca', latitude: 41.0869, longitude: 31.1239 }] },
  { city: 'Edirne', latitude: 41.6771, longitude: 26.5557, districts: [{ name: 'Merkez', latitude: 41.6771, longitude: 26.5557 }, { name: 'Keşan', latitude: 40.8558, longitude: 26.6303 }] },
  { city: 'Elazığ', latitude: 38.681, longitude: 39.2264, districts: [{ name: 'Merkez', latitude: 38.681, longitude: 39.2264 }] },
  { city: 'Erzincan', latitude: 39.75, longitude: 39.5, districts: [{ name: 'Merkez', latitude: 39.75, longitude: 39.5 }] },
  { city: 'Erzurum', latitude: 39.9043, longitude: 41.2679, districts: [{ name: 'Yakutiye', latitude: 39.9056, longitude: 41.2658 }, { name: 'Palandöken', latitude: 39.8833, longitude: 41.2667 }] },
  { city: 'Eskişehir', latitude: 39.7767, longitude: 30.5206, districts: [{ name: 'Odunpazarı', latitude: 39.7667, longitude: 30.5256 }, { name: 'Tepebaşı', latitude: 39.7861, longitude: 30.5036 }] },
  { city: 'Gaziantep', latitude: 37.0662, longitude: 37.3833, districts: [{ name: 'Şahinbey', latitude: 37.0581, longitude: 37.3761 }, { name: 'Şehitkamil', latitude: 37.0789, longitude: 37.3728 }] },
  { city: 'Giresun', latitude: 40.9128, longitude: 38.3895, districts: [{ name: 'Merkez', latitude: 40.9128, longitude: 38.3895 }] },
  { city: 'Gümüşhane', latitude: 40.4603, longitude: 39.4814, districts: [{ name: 'Merkez', latitude: 40.4603, longitude: 39.4814 }] },
  { city: 'Hakkari', latitude: 37.5833, longitude: 43.7333, districts: [{ name: 'Merkez', latitude: 37.5833, longitude: 43.7333 }] },
  { city: 'Hatay', latitude: 36.2023, longitude: 36.1613, districts: [{ name: 'Antakya', latitude: 36.2023, longitude: 36.1613 }, { name: 'İskenderun', latitude: 36.5872, longitude: 36.1733 }] },
  { city: 'Iğdır', latitude: 39.9167, longitude: 44.0333, districts: [{ name: 'Merkez', latitude: 39.9167, longitude: 44.0333 }] },
  { city: 'Isparta', latitude: 37.7648, longitude: 30.5566, districts: [{ name: 'Merkez', latitude: 37.7648, longitude: 30.5566 }] },
  { city: 'İstanbul', latitude: 41.0082, longitude: 28.9784, districts: [{ name: 'Beşiktaş', latitude: 41.0422, longitude: 29.0067 }, { name: 'Kadıköy', latitude: 40.9927, longitude: 29.0277 }, { name: 'Şişli', latitude: 41.0602, longitude: 28.9877 }, { name: 'Üsküdar', latitude: 41.0233, longitude: 29.0153 }, { name: 'Bakırköy', latitude: 40.9808, longitude: 28.8722 }, { name: 'Fatih', latitude: 41.0186, longitude: 28.9497 }, { name: 'Beyoğlu', latitude: 41.0369, longitude: 28.9775 }, { name: 'Ataşehir', latitude: 40.9833, longitude: 29.1167 }] },
  { city: 'İzmir', latitude: 38.4237, longitude: 27.1428, districts: [{ name: 'Konak', latitude: 38.4189, longitude: 27.1287 }, { name: 'Bornova', latitude: 38.4622, longitude: 27.2167 }, { name: 'Karşıyaka', latitude: 38.4603, longitude: 27.11 }, { name: 'Buca', latitude: 38.3853, longitude: 27.1756 }] },
  { city: 'Kahramanmaraş', latitude: 37.5858, longitude: 36.9371, districts: [{ name: 'Onikişubat', latitude: 37.5858, longitude: 36.915 }, { name: 'Dulkadiroğlu', latitude: 37.575, longitude: 36.95 }] },
  { city: 'Karabük', latitude: 41.2061, longitude: 32.6204, districts: [{ name: 'Merkez', latitude: 41.2061, longitude: 32.6204 }, { name: 'Safranbolu', latitude: 41.2508, longitude: 32.6942 }] },
  { city: 'Karaman', latitude: 37.1759, longitude: 33.2287, districts: [{ name: 'Merkez', latitude: 37.1759, longitude: 33.2287 }] },
  { city: 'Kars', latitude: 40.6167, longitude: 43.1, districts: [{ name: 'Merkez', latitude: 40.6167, longitude: 43.1 }] },
  { city: 'Kastamonu', latitude: 41.3887, longitude: 33.7827, districts: [{ name: 'Merkez', latitude: 41.3887, longitude: 33.7827 }] },
  { city: 'Kayseri', latitude: 38.7312, longitude: 35.4787, districts: [{ name: 'Melikgazi', latitude: 38.7267, longitude: 35.485 }, { name: 'Kocasinan', latitude: 38.7428, longitude: 35.475 }] },
  { city: 'Kırıkkale', latitude: 39.8468, longitude: 33.5153, districts: [{ name: 'Merkez', latitude: 39.8468, longitude: 33.5153 }] },
  { city: 'Kırklareli', latitude: 41.7333, longitude: 27.2167, districts: [{ name: 'Merkez', latitude: 41.7333, longitude: 27.2167 }, { name: 'Lüleburgaz', latitude: 41.4056, longitude: 27.3569 }] },
  { city: 'Kırşehir', latitude: 39.1425, longitude: 34.1709, districts: [{ name: 'Merkez', latitude: 39.1425, longitude: 34.1709 }] },
  { city: 'Kilis', latitude: 36.7184, longitude: 37.1212, districts: [{ name: 'Merkez', latitude: 36.7184, longitude: 37.1212 }] },
  { city: 'Kocaeli', latitude: 40.8533, longitude: 29.8815, districts: [{ name: 'İzmit', latitude: 40.7654, longitude: 29.9408 }, { name: 'Gebze', latitude: 40.8028, longitude: 29.4307 }] },
  { city: 'Konya', latitude: 37.8746, longitude: 32.4932, districts: [{ name: 'Selçuklu', latitude: 37.9014, longitude: 32.4925 }, { name: 'Meram', latitude: 37.8572, longitude: 32.4633 }] },
  { city: 'Kütahya', latitude: 39.4167, longitude: 29.9833, districts: [{ name: 'Merkez', latitude: 39.4167, longitude: 29.9833 }] },
  { city: 'Malatya', latitude: 38.3552, longitude: 38.3095, districts: [{ name: 'Battalgazi', latitude: 38.3552, longitude: 38.32 }, { name: 'Yeşilyurt', latitude: 38.3, longitude: 38.25 }] },
  { city: 'Manisa', latitude: 38.6191, longitude: 27.4289, districts: [{ name: 'Yunusemre', latitude: 38.6186, longitude: 27.405 }, { name: 'Akhisar', latitude: 38.9186, longitude: 27.84 }] },
  { city: 'Mardin', latitude: 37.3212, longitude: 40.7245, districts: [{ name: 'Artuklu', latitude: 37.3212, longitude: 40.7245 }] },
  { city: 'Mersin', latitude: 36.8121, longitude: 34.6415, districts: [{ name: 'Yenişehir', latitude: 36.7942, longitude: 34.5819 }, { name: 'Mezitli', latitude: 36.7589, longitude: 34.5442 }, { name: 'Tarsus', latitude: 36.9167, longitude: 34.8833 }] },
  { city: 'Muğla', latitude: 37.2153, longitude: 28.3636, districts: [{ name: 'Menteşe', latitude: 37.2153, longitude: 28.3636 }, { name: 'Bodrum', latitude: 37.0344, longitude: 27.4305 }, { name: 'Fethiye', latitude: 36.6514, longitude: 29.1231 }] },
  { city: 'Muş', latitude: 38.7433, longitude: 41.5065, districts: [{ name: 'Merkez', latitude: 38.7433, longitude: 41.5065 }] },
  { city: 'Nevşehir', latitude: 38.6244, longitude: 34.7239, districts: [{ name: 'Merkez', latitude: 38.6244, longitude: 34.7239 }, { name: 'Ürgüp', latitude: 38.6319, longitude: 34.9131 }] },
  { city: 'Niğde', latitude: 37.9667, longitude: 34.6833, districts: [{ name: 'Merkez', latitude: 37.9667, longitude: 34.6833 }] },
  { city: 'Ordu', latitude: 40.9839, longitude: 37.8764, districts: [{ name: 'Altınordu', latitude: 40.9839, longitude: 37.8764 }] },
  { city: 'Osmaniye', latitude: 37.0742, longitude: 36.2478, districts: [{ name: 'Merkez', latitude: 37.0742, longitude: 36.2478 }] },
  { city: 'Rize', latitude: 41.0201, longitude: 40.5234, districts: [{ name: 'Merkez', latitude: 41.0201, longitude: 40.5234 }] },
  { city: 'Sakarya', latitude: 40.7569, longitude: 30.3783, districts: [{ name: 'Adapazarı', latitude: 40.7761, longitude: 30.4033 }, { name: 'Serdivan', latitude: 40.7617, longitude: 30.3522 }] },
  { city: 'Samsun', latitude: 41.2867, longitude: 36.33, districts: [{ name: 'İlkadım', latitude: 41.2867, longitude: 36.33 }, { name: 'Atakum', latitude: 41.3333, longitude: 36.2667 }] },
  { city: 'Siirt', latitude: 37.9333, longitude: 41.95, districts: [{ name: 'Merkez', latitude: 37.9333, longitude: 41.95 }] },
  { city: 'Sinop', latitude: 42.0231, longitude: 35.1531, districts: [{ name: 'Merkez', latitude: 42.0231, longitude: 35.1531 }] },
  { city: 'Sivas', latitude: 39.7477, longitude: 37.0179, districts: [{ name: 'Merkez', latitude: 39.7477, longitude: 37.0179 }] },
  { city: 'Şanlıurfa', latitude: 37.1591, longitude: 38.7969, districts: [{ name: 'Haliliye', latitude: 37.1683, longitude: 38.795 }, { name: 'Karaköprü', latitude: 37.2117, longitude: 38.7958 }] },
  { city: 'Şırnak', latitude: 37.5164, longitude: 42.4611, districts: [{ name: 'Merkez', latitude: 37.5164, longitude: 42.4611 }, { name: 'Cizre', latitude: 37.3303, longitude: 42.1869 }] },
  { city: 'Tekirdağ', latitude: 40.9833, longitude: 27.5167, districts: [{ name: 'Süleymanpaşa', latitude: 40.9781, longitude: 27.5117 }, { name: 'Çorlu', latitude: 41.1592, longitude: 27.8 }, { name: 'Çerkezköy', latitude: 41.2839, longitude: 28.0003 }] },
  { city: 'Tokat', latitude: 40.3167, longitude: 36.55, districts: [{ name: 'Merkez', latitude: 40.3167, longitude: 36.55 }] },
  { city: 'Trabzon', latitude: 41.0015, longitude: 39.7178, districts: [{ name: 'Ortahisar', latitude: 41.0015, longitude: 39.7178 }, { name: 'Akçaabat', latitude: 41.0217, longitude: 39.5697 }] },
  { city: 'Tunceli', latitude: 39.1079, longitude: 39.5401, districts: [{ name: 'Merkez', latitude: 39.1079, longitude: 39.5401 }] },
  { city: 'Uşak', latitude: 38.6823, longitude: 29.4082, districts: [{ name: 'Merkez', latitude: 38.6823, longitude: 29.4082 }] },
  { city: 'Van', latitude: 38.4891, longitude: 43.4089, districts: [{ name: 'İpekyolu', latitude: 38.4942, longitude: 43.38 }, { name: 'Erciş', latitude: 39.0289, longitude: 43.3592 }] },
  { city: 'Yalova', latitude: 40.65, longitude: 29.2667, districts: [{ name: 'Merkez', latitude: 40.65, longitude: 29.2667 }] },
  { city: 'Yozgat', latitude: 39.8181, longitude: 34.8147, districts: [{ name: 'Merkez', latitude: 39.8181, longitude: 34.8147 }] },
  { city: 'Zonguldak', latitude: 41.4564, longitude: 31.7987, districts: [{ name: 'Merkez', latitude: 41.4564, longitude: 31.7987 }, { name: 'Karadeniz Ereğli', latitude: 41.2819, longitude: 31.4192 }] },
];

export function mapWmoCodeTR(code) {
  const c = Number(code);
  if (c === 0) return { condition: 'Açık', icon_key: 'sun' };
  if (c === 1) return { condition: 'Az Bulutlu', icon_key: 'partly-cloudy' };
  if (c === 2) return { condition: 'Parçalı Bulutlu', icon_key: 'partly-cloudy' };
  if (c === 3) return { condition: 'Çok Bulutlu', icon_key: 'cloudy' };
  if (c === 45 || c === 48) return { condition: 'Sisli', icon_key: 'fog' };
  if ([51, 53, 55, 56, 57].includes(c)) return { condition: 'Çiseleme', icon_key: 'rain' };
  if ([61, 63, 65, 66, 67, 80, 81, 82].includes(c)) return { condition: 'Yağmurlu', icon_key: 'rain' };
  if ([71, 73, 75, 77, 85, 86].includes(c)) return { condition: 'Kar Yağışlı', icon_key: 'snow' };
  if ([95, 96, 99].includes(c)) return { condition: 'Fırtınalı', icon_key: 'storm' };
  return { condition: 'Bulutlu', icon_key: 'cloudy' };
}

export function lookupBuiltinCoords(city, district) {
  const cTrim = String(city || '').trim().toLocaleLowerCase('tr-TR');
  const dTrim = String(district || '').trim().toLocaleLowerCase('tr-TR');
  for (const p of TURKEY_PROVINCES) {
    if (p.city.toLocaleLowerCase('tr-TR') === cTrim) {
      if (dTrim) {
        const dist = p.districts.find((d) => d.name.toLocaleLowerCase('tr-TR') === dTrim);
        if (dist) return { lat: dist.latitude, lon: dist.longitude, exact: true };
      }
      if (!dTrim || dTrim === 'merkez') {
        return { lat: p.latitude, lon: p.longitude, exact: true };
      }
      return { lat: p.latitude, lon: p.longitude, exact: false };
    }
  }
  return { lat: 0, lon: 0, exact: false };
}

export async function geocodeLocation(city, district) {
  const cTrim = String(city || '').trim();
  const dTrim = String(district || '').trim();
  const builtin = lookupBuiltinCoords(cTrim, dTrim);
  if (builtin.exact) {
    return { city: cTrim, district: dTrim, latitude: builtin.lat, longitude: builtin.lon, source: 'builtin' };
  }
  const query = dTrim || cTrim;
  if (!query) throw new Error('Şehir veya ilçe adı giriniz');

  try {
    const endpoint = `https://geocoding-api.open-meteo.com/v1/search?name=${encodeURIComponent(query)}&count=8&language=tr&countryCode=TR`;
    const resp = await fetch(endpoint, { signal: AbortSignal.timeout(6000) });
    if (resp.ok) {
      const payload = await resp.json();
      if (Array.isArray(payload?.results) && payload.results.length > 0) {
        let best = payload.results[0];
        if (cTrim) {
          const match = payload.results.find(
            (r) => String(r.admin1 || '').toLocaleLowerCase('tr-TR').includes(cTrim.toLocaleLowerCase('tr-TR'))
          );
          if (match) best = match;
        }
        const resCity = cTrim || best.admin1 || best.name;
        const resDist = dTrim || (best.name !== resCity ? best.name : '');
        return {
          city: resCity,
          district: resDist,
          latitude: Number(best.latitude),
          longitude: Number(best.longitude),
          source: 'open-meteo-geocode',
        };
      }
    }
  } catch {}

  if (builtin.lat !== 0 && builtin.lon !== 0) {
    return { city: cTrim, district: dTrim, latitude: builtin.lat, longitude: builtin.lon, source: 'province-fallback' };
  }
  throw new Error(`Konum koordinatları bulunamadı: ${cTrim} ${dTrim}`.trim());
}

export class WeatherService {
  constructor(cfg) {
    this.cfg = cfg.weather;
    this.cacheFile = cfg.weather.cache_file_abs;
    this.locations = Array.isArray(cfg.weather.locations) ? cfg.weather.locations.map((l) => ({ ...l })) : [];
    const cached = readJsonSync(this.cacheFile, []);
    this.cities = Array.isArray(cached) ? cached : [];
    this.onUpdate = null;
    this.timer = null;

    if (this.cities.length === 0 && this.locations.length > 0) {
      this.cities = this.locations.map((loc) => ({
        city: loc.city,
        district: loc.district || '',
        latitude: Number(loc.latitude),
        longitude: Number(loc.longitude),
        temp_c: 15,
        feels_like_c: 14,
        condition: 'Parçalı Bulutlu',
        condition_code: 2,
        icon_key: 'partly-cloudy',
        humidity: 60,
        wind_kmh: 8,
        updated_at: new Date().toISOString(),
        source: 'initial',
        is_stale: true,
      }));
    }
  }

  setOnUpdate(fn) {
    this.onUpdate = fn;
  }

  list() {
    return structuredClone(this.cities);
  }

  current() {
    return this.cities.length ? structuredClone(this.cities[0]) : null;
  }

  start() {
    const mins = Math.max(5, Number(this.cfg.refresh_minutes) || 15);
    this.timer = setInterval(() => {
      void this.refresh().catch(() => {});
    }, mins * 60 * 1000);
    this.timer.unref?.();
    // Non-blocking background refresh
    void this.refresh().catch(() => {});
  }

  stop() {
    if (this.timer) {
      clearInterval(this.timer);
      this.timer = null;
    }
  }

  async _fetchLocation(loc) {
    const lat = Number(loc.latitude);
    const lon = Number(loc.longitude);
    if (!Number.isFinite(lat) || !Number.isFinite(lon)) return null;
    if (this.cfg.provider === 'mock') {
      return {
        city: loc.city,
        district: loc.district || '',
        latitude: lat,
        longitude: lon,
        temp_c: 18,
        feels_like_c: 17,
        condition: 'Açık',
        condition_code: 0,
        icon_key: 'sun',
        humidity: 55,
        wind_kmh: 10,
        updated_at: new Date().toISOString(),
        source: 'mock',
        is_stale: false,
      };
    }

    const url = `https://api.open-meteo.com/v1/forecast?latitude=${encodeURIComponent(lat)}&longitude=${encodeURIComponent(lon)}&current=temperature_2m,relative_humidity_2m,apparent_temperature,weather_code,wind_speed_10m&timezone=Europe%2FIstanbul`;
    const resp = await fetch(url, { signal: AbortSignal.timeout(7000) });
    if (!resp.ok) throw new Error(`Open-Meteo HTTP ${resp.status}`);
    const data = await resp.json();
    const cur = data?.current || {};
    const mapped = mapWmoCodeTR(cur.weather_code ?? 2);
    return {
      city: loc.city,
      district: loc.district || '',
      latitude: lat,
      longitude: lon,
      temp_c: Number(cur.temperature_2m ?? 15),
      feels_like_c: Number(cur.apparent_temperature ?? cur.temperature_2m ?? 15),
      condition: mapped.condition,
      condition_code: Number(cur.weather_code ?? 2),
      icon_key: mapped.icon_key,
      humidity: Math.round(Number(cur.relative_humidity_2m ?? 60)),
      wind_kmh: Number(cur.wind_speed_10m ?? 0),
      updated_at: new Date().toISOString(),
      source: 'open-meteo',
      is_stale: false,
    };
  }

  async refresh() {
    if (!this.locations.length) return;
    const next = [];
    let anySuccess = false;
    for (const loc of this.locations) {
      try {
        const w = await this._fetchLocation(loc);
        if (w) {
          next.push(w);
          anySuccess = true;
        }
      } catch {
        const prev = this.cities.find((c) => c.city === loc.city);
        if (prev) next.push({ ...prev, is_stale: true });
      }
    }
    if (next.length > 0) {
      this.cities = next;
      writeJsonAtomicSync(this.cacheFile, this.cities);
      if (typeof this.onUpdate === 'function') this.onUpdate(this.list());
    }
    if (!anySuccess) {
      throw new Error('Hava durumu verisi güncellenemedi (ağ erişimi yok veya zaman aşımı)');
    }
  }

  async setLocation(loc) {
    let lat = Number(loc.latitude);
    let lon = Number(loc.longitude);
    const city = String(loc.city || '').trim();
    const district = String(loc.district || '').trim();
    if (!lat && !lon) {
      const geo = await geocodeLocation(city, district);
      lat = geo.latitude;
      lon = geo.longitude;
    }
    const newLoc = { city, district, latitude: lat, longitude: lon };
    const existingIdx = this.locations.findIndex(
      (l) => l.city.toLocaleLowerCase('tr-TR') === city.toLocaleLowerCase('tr-TR')
    );
    if (existingIdx >= 0) {
      this.locations.splice(existingIdx, 1);
    }
    this.locations.unshift(newLoc);
    if (this.locations.length > 8) this.locations = this.locations.slice(0, 8);
    await this.refresh();
  }
}

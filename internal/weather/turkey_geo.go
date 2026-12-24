package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DistrictCoord represents a Turkish district/town with its geographic coordinates.
type DistrictCoord struct {
	Name      string  `json:"name"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// ProvinceCatalog represents a Turkish province and its key districts.
type ProvinceCatalog struct {
	City      string          `json:"city"`
	Latitude  float64         `json:"latitude"`
	Longitude float64         `json:"longitude"`
	Districts []DistrictCoord `json:"districts"`
}

// GeocodeResult is returned by /api/weather/geocode.
type GeocodeResult struct {
	City      string  `json:"city"`
	District  string  `json:"district"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Source    string  `json:"source"`
}

var turkeyProvinces = []ProvinceCatalog{
	{City: "Adana", Latitude: 37.0000, Longitude: 35.3213, Districts: []DistrictCoord{
		{Name: "Seyhan", Latitude: 36.9914, Longitude: 35.3308},
		{Name: "Çukurova", Latitude: 37.0496, Longitude: 35.2581},
		{Name: "Yüreğir", Latitude: 36.9854, Longitude: 35.3742},
		{Name: "Sarıçam", Latitude: 37.0422, Longitude: 35.4241},
		{Name: "Ceyhan", Latitude: 37.0247, Longitude: 35.8175},
		{Name: "Kozan", Latitude: 37.4552, Longitude: 35.8157},
	}},
	{City: "Adıyaman", Latitude: 37.7648, Longitude: 38.2786, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 37.7648, Longitude: 38.2786},
		{Name: "Kahta", Latitude: 37.7819, Longitude: 38.6217},
		{Name: "Besni", Latitude: 37.6939, Longitude: 37.8619},
		{Name: "Gölbaşı", Latitude: 37.7836, Longitude: 37.6383},
	}},
	{City: "Afyonkarahisar", Latitude: 38.7507, Longitude: 30.5567, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 38.7507, Longitude: 30.5567},
		{Name: "Sandıklı", Latitude: 38.4647, Longitude: 30.2703},
		{Name: "Dinar", Latitude: 38.0650, Longitude: 30.1658},
		{Name: "Bolvadin", Latitude: 38.7111, Longitude: 31.0486},
	}},
	{City: "Ağrı", Latitude: 39.7191, Longitude: 43.0503, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 39.7191, Longitude: 43.0503},
		{Name: "Doğubayazıt", Latitude: 39.5469, Longitude: 44.0842},
		{Name: "Patnos", Latitude: 39.2342, Longitude: 42.8639},
	}},
	{City: "Aksaray", Latitude: 38.3687, Longitude: 34.0370, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 38.3687, Longitude: 34.0370},
		{Name: "Ortaköy", Latitude: 38.7369, Longitude: 34.0389},
		{Name: "Eskil", Latitude: 38.4017, Longitude: 33.4125},
	}},
	{City: "Amasya", Latitude: 40.6499, Longitude: 35.8353, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.6499, Longitude: 35.8353},
		{Name: "Merzifon", Latitude: 40.8736, Longitude: 35.4619},
		{Name: "Suluova", Latitude: 40.8317, Longitude: 35.6475},
	}},
	{City: "Ankara", Latitude: 39.9334, Longitude: 32.8597, Districts: []DistrictCoord{
		{Name: "Çankaya", Latitude: 39.9179, Longitude: 32.8627},
		{Name: "Keçiören", Latitude: 39.9850, Longitude: 32.8636},
		{Name: "Yenimahalle", Latitude: 39.9647, Longitude: 32.8111},
		{Name: "Mamak", Latitude: 39.9278, Longitude: 32.9183},
		{Name: "Etimesgut", Latitude: 39.9461, Longitude: 32.6772},
		{Name: "Sincan", Latitude: 39.9736, Longitude: 32.5819},
		{Name: "Altındağ", Latitude: 39.9425, Longitude: 32.8644},
		{Name: "Gölbaşı", Latitude: 39.7928, Longitude: 32.8056},
		{Name: "Pursaklar", Latitude: 40.0394, Longitude: 32.9022},
		{Name: "Polatlı", Latitude: 39.5842, Longitude: 32.1472},
	}},
	{City: "Antalya", Latitude: 36.8969, Longitude: 30.7133, Districts: []DistrictCoord{
		{Name: "Muratpaşa", Latitude: 36.8841, Longitude: 30.7056},
		{Name: "Konyaaltı", Latitude: 36.8772, Longitude: 30.6308},
		{Name: "Kepez", Latitude: 36.9328, Longitude: 30.7128},
		{Name: "Alanya", Latitude: 36.5438, Longitude: 31.9998},
		{Name: "Manavgat", Latitude: 36.7867, Longitude: 31.4431},
		{Name: "Kaş", Latitude: 36.2017, Longitude: 29.6378},
		{Name: "Kemer", Latitude: 36.5978, Longitude: 30.5606},
	}},
	{City: "Ardahan", Latitude: 41.1105, Longitude: 42.7022, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 41.1105, Longitude: 42.7022},
		{Name: "Göle", Latitude: 40.7950, Longitude: 42.6078},
	}},
	{City: "Artvin", Latitude: 41.1828, Longitude: 41.8183, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 41.1828, Longitude: 41.8183},
		{Name: "Hopa", Latitude: 41.3917, Longitude: 41.4189},
		{Name: "Arhavi", Latitude: 41.3514, Longitude: 41.3075},
	}},
	{City: "Aydın", Latitude: 37.8560, Longitude: 27.8416, Districts: []DistrictCoord{
		{Name: "Efeler", Latitude: 37.8444, Longitude: 27.8458},
		{Name: "Kuşadası", Latitude: 37.8579, Longitude: 27.2610},
		{Name: "Didim", Latitude: 37.3756, Longitude: 27.2672},
		{Name: "Nazilli", Latitude: 37.9125, Longitude: 28.3206},
		{Name: "Söke", Latitude: 37.7525, Longitude: 27.4094},
	}},
	{City: "Balıkesir", Latitude: 39.6484, Longitude: 27.8826, Districts: []DistrictCoord{
		{Name: "Altıeylül", Latitude: 39.6422, Longitude: 27.8828},
		{Name: "Karesi", Latitude: 39.6542, Longitude: 27.8822},
		{Name: "Bandırma", Latitude: 40.3522, Longitude: 27.9767},
		{Name: "Edremit", Latitude: 39.5961, Longitude: 27.0244},
		{Name: "Ayvalık", Latitude: 39.3192, Longitude: 26.6939},
	}},
	{City: "Bartın", Latitude: 41.6344, Longitude: 32.3375, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 41.6344, Longitude: 32.3375},
		{Name: "Amasra", Latitude: 41.7464, Longitude: 32.3861},
	}},
	{City: "Batman", Latitude: 37.8812, Longitude: 41.1351, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 37.8812, Longitude: 41.1351},
		{Name: "Kozluk", Latitude: 38.1908, Longitude: 41.4903},
	}},
	{City: "Bayburt", Latitude: 40.2552, Longitude: 40.2249, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.2552, Longitude: 40.2249},
	}},
	{City: "Bilecik", Latitude: 40.1501, Longitude: 29.9831, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.1501, Longitude: 29.9831},
		{Name: "Bozüyük", Latitude: 39.9078, Longitude: 30.0367},
	}},
	{City: "Bingöl", Latitude: 38.8855, Longitude: 40.4966, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 38.8855, Longitude: 40.4966},
		{Name: "Genç", Latitude: 38.7503, Longitude: 40.5569},
	}},
	{City: "Bitlis", Latitude: 38.4006, Longitude: 42.1095, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 38.4006, Longitude: 42.1095},
		{Name: "Tatvan", Latitude: 38.5008, Longitude: 42.2817},
		{Name: "Ahlat", Latitude: 38.7528, Longitude: 42.4950},
	}},
	{City: "Bolu", Latitude: 40.7392, Longitude: 31.6089, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.7392, Longitude: 31.6089},
		{Name: "Gerede", Latitude: 40.7997, Longitude: 32.1967},
	}},
	{City: "Burdur", Latitude: 37.7203, Longitude: 30.2908, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 37.7203, Longitude: 30.2908},
		{Name: "Bucak", Latitude: 37.4592, Longitude: 30.5950},
	}},
	{City: "Bursa", Latitude: 40.1885, Longitude: 29.0610, Districts: []DistrictCoord{
		{Name: "Osmangazi", Latitude: 40.1833, Longitude: 29.0600},
		{Name: "Nilüfer", Latitude: 40.2119, Longitude: 28.9839},
		{Name: "Yıldırım", Latitude: 40.1856, Longitude: 29.1061},
		{Name: "İnegöl", Latitude: 40.0781, Longitude: 29.5133},
		{Name: "Gemlik", Latitude: 40.4317, Longitude: 29.1567},
		{Name: "Mudanya", Latitude: 40.3767, Longitude: 28.8822},
	}},
	{City: "Çanakkale", Latitude: 40.1553, Longitude: 26.4142, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.1553, Longitude: 26.4142},
		{Name: "Biga", Latitude: 40.2281, Longitude: 27.2422},
		{Name: "Gelibolu", Latitude: 40.4103, Longitude: 26.6708},
		{Name: "Bozcaada", Latitude: 39.8350, Longitude: 26.0717},
	}},
	{City: "Çankırı", Latitude: 40.6013, Longitude: 33.6134, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.6013, Longitude: 33.6134},
		{Name: "Çerkeş", Latitude: 40.8136, Longitude: 32.8936},
	}},
	{City: "Çorum", Latitude: 40.5506, Longitude: 34.9556, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.5506, Longitude: 34.9556},
		{Name: "Sungurlu", Latitude: 40.1672, Longitude: 34.3739},
		{Name: "Osmancık", Latitude: 40.9733, Longitude: 34.8011},
	}},
	{City: "Denizli", Latitude: 37.7765, Longitude: 29.0864, Districts: []DistrictCoord{
		{Name: "Pamukkale", Latitude: 37.8108, Longitude: 29.1156},
		{Name: "Merkezefendi", Latitude: 37.7783, Longitude: 29.0706},
		{Name: "Çivril", Latitude: 38.3014, Longitude: 29.7386},
	}},
	{City: "Diyarbakır", Latitude: 37.9144, Longitude: 40.2306, Districts: []DistrictCoord{
		{Name: "Bağlar", Latitude: 37.9089, Longitude: 40.2094},
		{Name: "Kayapınar", Latitude: 37.9347, Longitude: 40.1819},
		{Name: "Yenişehir", Latitude: 37.9250, Longitude: 40.2250},
		{Name: "Sur", Latitude: 37.9125, Longitude: 40.2367},
		{Name: "Ergani", Latitude: 38.2672, Longitude: 39.7617},
	}},
	{City: "Düzce", Latitude: 40.8438, Longitude: 31.1565, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.8438, Longitude: 31.1565},
		{Name: "Akçakoca", Latitude: 41.0869, Longitude: 31.1239},
	}},
	{City: "Edirne", Latitude: 41.6771, Longitude: 26.5557, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 41.6771, Longitude: 26.5557},
		{Name: "Keşan", Latitude: 40.8558, Longitude: 26.6303},
		{Name: "Uzunköprü", Latitude: 41.2694, Longitude: 26.6861},
	}},
	{City: "Elazığ", Latitude: 38.6810, Longitude: 39.2264, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 38.6810, Longitude: 39.2264},
		{Name: "Kovancılar", Latitude: 38.7186, Longitude: 39.8656},
	}},
	{City: "Erzincan", Latitude: 39.7500, Longitude: 39.5000, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 39.7500, Longitude: 39.5000},
		{Name: "Tercan", Latitude: 39.7772, Longitude: 40.3828},
	}},
	{City: "Erzurum", Latitude: 39.9043, Longitude: 41.2679, Districts: []DistrictCoord{
		{Name: "Yakutiye", Latitude: 39.9056, Longitude: 41.2658},
		{Name: "Palandöken", Latitude: 39.8833, Longitude: 41.2667},
		{Name: "Aziziye", Latitude: 39.9417, Longitude: 41.1028},
		{Name: "Oltu", Latitude: 40.5486, Longitude: 41.9972},
	}},
	{City: "Eskişehir", Latitude: 39.7767, Longitude: 30.5206, Districts: []DistrictCoord{
		{Name: "Odunpazarı", Latitude: 39.7667, Longitude: 30.5256},
		{Name: "Tepebaşı", Latitude: 39.7861, Longitude: 30.5036},
		{Name: "Sivrihisar", Latitude: 39.4500, Longitude: 31.5378},
	}},
	{City: "Gaziantep", Latitude: 37.0662, Longitude: 37.3833, Districts: []DistrictCoord{
		{Name: "Şahinbey", Latitude: 37.0581, Longitude: 37.3761},
		{Name: "Şehitkamil", Latitude: 37.0789, Longitude: 37.3728},
		{Name: "Nizip", Latitude: 37.0097, Longitude: 37.7942},
	}},
	{City: "Giresun", Latitude: 40.9128, Longitude: 38.3895, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.9128, Longitude: 38.3895},
		{Name: "Bulancak", Latitude: 40.9372, Longitude: 38.2292},
	}},
	{City: "Gümüşhane", Latitude: 40.4603, Longitude: 39.4814, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.4603, Longitude: 39.4814},
		{Name: "Kelkit", Latitude: 40.1283, Longitude: 39.4356},
	}},
	{City: "Hakkari", Latitude: 37.5833, Longitude: 43.7333, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 37.5833, Longitude: 43.7333},
		{Name: "Yüksekova", Latitude: 37.5736, Longitude: 44.2872},
	}},
	{City: "Hatay", Latitude: 36.2023, Longitude: 36.1613, Districts: []DistrictCoord{
		{Name: "Antakya", Latitude: 36.2023, Longitude: 36.1613},
		{Name: "İskenderun", Latitude: 36.5872, Longitude: 36.1733},
		{Name: "Defne", Latitude: 36.1856, Longitude: 36.1489},
		{Name: "Dörtyol", Latitude: 36.8439, Longitude: 36.2244},
	}},
	{City: "Iğdır", Latitude: 39.9167, Longitude: 44.0333, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 39.9167, Longitude: 44.0333},
	}},
	{City: "Isparta", Latitude: 37.7648, Longitude: 30.5566, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 37.7648, Longitude: 30.5566},
		{Name: "Eğirdir", Latitude: 37.8736, Longitude: 30.8492},
		{Name: "Yalvaç", Latitude: 38.2956, Longitude: 31.1778},
	}},
	{City: "İstanbul", Latitude: 41.0082, Longitude: 28.9784, Districts: []DistrictCoord{
		{Name: "Beşiktaş", Latitude: 41.0422, Longitude: 29.0067},
		{Name: "Kadıköy", Latitude: 40.9927, Longitude: 29.0277},
		{Name: "Şişli", Latitude: 41.0602, Longitude: 28.9877},
		{Name: "Üsküdar", Latitude: 41.0233, Longitude: 29.0153},
		{Name: "Bakırköy", Latitude: 40.9808, Longitude: 28.8722},
		{Name: "Fatih", Latitude: 41.0186, Longitude: 28.9497},
		{Name: "Beyoğlu", Latitude: 41.0369, Longitude: 28.9775},
		{Name: "Sarıyer", Latitude: 41.1667, Longitude: 29.0500},
		{Name: "Ataşehir", Latitude: 40.9833, Longitude: 29.1167},
		{Name: "Ümraniye", Latitude: 41.0167, Longitude: 29.1167},
		{Name: "Pendik", Latitude: 40.8756, Longitude: 29.2333},
		{Name: "Kartal", Latitude: 40.8886, Longitude: 29.1856},
		{Name: "Maltepe", Latitude: 40.9333, Longitude: 29.1333},
		{Name: "Başakşehir", Latitude: 41.0933, Longitude: 28.8028},
		{Name: "Beylikdüzü", Latitude: 41.0019, Longitude: 28.6414},
		{Name: "Esenyurt", Latitude: 41.0342, Longitude: 28.6803},
		{Name: "Küçükçekmece", Latitude: 41.0000, Longitude: 28.7800},
		{Name: "Büyükçekmece", Latitude: 41.0200, Longitude: 28.5800},
		{Name: "Silivri", Latitude: 41.0739, Longitude: 28.2469},
	}},
	{City: "İzmir", Latitude: 38.4237, Longitude: 27.1428, Districts: []DistrictCoord{
		{Name: "Konak", Latitude: 38.4189, Longitude: 27.1287},
		{Name: "Bornova", Latitude: 38.4622, Longitude: 27.2167},
		{Name: "Karşıyaka", Latitude: 38.4603, Longitude: 27.1100},
		{Name: "Buca", Latitude: 38.3853, Longitude: 27.1756},
		{Name: "Çiğli", Latitude: 38.4967, Longitude: 27.0633},
		{Name: "Gaziemir", Latitude: 38.3239, Longitude: 27.1417},
		{Name: "Urla", Latitude: 38.3228, Longitude: 26.7647},
		{Name: "Çeşme", Latitude: 38.3228, Longitude: 26.3064},
	}},
	{City: "Kahramanmaraş", Latitude: 37.5858, Longitude: 36.9371, Districts: []DistrictCoord{
		{Name: "Onikişubat", Latitude: 37.5858, Longitude: 36.9150},
		{Name: "Dulkadiroğlu", Latitude: 37.5750, Longitude: 36.9500},
		{Name: "Elbistan", Latitude: 38.2058, Longitude: 37.1983},
	}},
	{City: "Karabük", Latitude: 41.2061, Longitude: 32.6204, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 41.2061, Longitude: 32.6204},
		{Name: "Safranbolu", Latitude: 41.2508, Longitude: 32.6942},
	}},
	{City: "Karaman", Latitude: 37.1759, Longitude: 33.2287, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 37.1759, Longitude: 33.2287},
		{Name: "Ermenek", Latitude: 36.6392, Longitude: 32.8925},
	}},
	{City: "Kars", Latitude: 40.6167, Longitude: 43.1000, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.6167, Longitude: 43.1000},
		{Name: "Sarıkamış", Latitude: 40.3333, Longitude: 42.5833},
	}},
	{City: "Kastamonu", Latitude: 41.3887, Longitude: 33.7827, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 41.3887, Longitude: 33.7827},
		{Name: "Tosya", Latitude: 41.0156, Longitude: 34.0403},
	}},
	{City: "Kayseri", Latitude: 38.7312, Longitude: 35.4787, Districts: []DistrictCoord{
		{Name: "Melikgazi", Latitude: 38.7267, Longitude: 35.4850},
		{Name: "Kocasinan", Latitude: 38.7428, Longitude: 35.4750},
		{Name: "Talas", Latitude: 38.6908, Longitude: 35.5539},
	}},
	{City: "Kırıkkale", Latitude: 39.8468, Longitude: 33.5153, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 39.8468, Longitude: 33.5153},
	}},
	{City: "Kırklareli", Latitude: 41.7333, Longitude: 27.2167, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 41.7333, Longitude: 27.2167},
		{Name: "Lüleburgaz", Latitude: 41.4056, Longitude: 27.3569},
		{Name: "Babaeski", Latitude: 41.4325, Longitude: 27.0931},
	}},
	{City: "Kırşehir", Latitude: 39.1425, Longitude: 34.1709, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 39.1425, Longitude: 34.1709},
		{Name: "Kaman", Latitude: 39.3572, Longitude: 33.7239},
	}},
	{City: "Kilis", Latitude: 36.7184, Longitude: 37.1212, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 36.7184, Longitude: 37.1212},
	}},
	{City: "Kocaeli", Latitude: 40.8533, Longitude: 29.8815, Districts: []DistrictCoord{
		{Name: "İzmit", Latitude: 40.7654, Longitude: 29.9408},
		{Name: "Gebze", Latitude: 40.8028, Longitude: 29.4307},
		{Name: "Darıca", Latitude: 40.7739, Longitude: 29.3750},
		{Name: "Gölcük", Latitude: 40.7167, Longitude: 29.8167},
		{Name: "Kartepe", Latitude: 40.7533, Longitude: 30.0233},
	}},
	{City: "Konya", Latitude: 37.8746, Longitude: 32.4932, Districts: []DistrictCoord{
		{Name: "Selçuklu", Latitude: 37.9014, Longitude: 32.4925},
		{Name: "Meram", Latitude: 37.8572, Longitude: 32.4633},
		{Name: "Karatay", Latitude: 37.8722, Longitude: 32.5178},
		{Name: "Ereğli", Latitude: 37.5133, Longitude: 34.0467},
		{Name: "Akşehir", Latitude: 38.3575, Longitude: 31.4164},
	}},
	{City: "Kütahya", Latitude: 39.4167, Longitude: 29.9833, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 39.4167, Longitude: 29.9833},
		{Name: "Tavşanlı", Latitude: 39.5439, Longitude: 29.4961},
	}},
	{City: "Malatya", Latitude: 38.3552, Longitude: 38.3095, Districts: []DistrictCoord{
		{Name: "Battalgazi", Latitude: 38.3552, Longitude: 38.3200},
		{Name: "Yeşilyurt", Latitude: 38.3000, Longitude: 38.2500},
	}},
	{City: "Manisa", Latitude: 38.6191, Longitude: 27.4289, Districts: []DistrictCoord{
		{Name: "Yunusemre", Latitude: 38.6186, Longitude: 27.4050},
		{Name: "Şehzadeler", Latitude: 38.6131, Longitude: 27.4342},
		{Name: "Akhisar", Latitude: 38.9186, Longitude: 27.8400},
		{Name: "Turgutlu", Latitude: 38.4969, Longitude: 27.7019},
		{Name: "Salihli", Latitude: 38.4831, Longitude: 28.1392},
	}},
	{City: "Mardin", Latitude: 37.3212, Longitude: 40.7245, Districts: []DistrictCoord{
		{Name: "Artuklu", Latitude: 37.3212, Longitude: 40.7245},
		{Name: "Kızıltepe", Latitude: 37.1939, Longitude: 40.5861},
		{Name: "Midyat", Latitude: 37.4244, Longitude: 41.3392},
	}},
	{City: "Mersin", Latitude: 36.8121, Longitude: 34.6415, Districts: []DistrictCoord{
		{Name: "Yenişehir", Latitude: 36.7942, Longitude: 34.5819},
		{Name: "Mezitli", Latitude: 36.7589, Longitude: 34.5442},
		{Name: "Toroslar", Latitude: 36.8261, Longitude: 34.6200},
		{Name: "Akdeniz", Latitude: 36.8000, Longitude: 34.6333},
		{Name: "Tarsus", Latitude: 36.9167, Longitude: 34.8833},
		{Name: "Erdemli", Latitude: 36.6050, Longitude: 34.3083},
	}},
	{City: "Muğla", Latitude: 37.2153, Longitude: 28.3636, Districts: []DistrictCoord{
		{Name: "Menteşe", Latitude: 37.2153, Longitude: 28.3636},
		{Name: "Bodrum", Latitude: 37.0344, Longitude: 27.4305},
		{Name: "Fethiye", Latitude: 36.6514, Longitude: 29.1231},
		{Name: "Marmaris", Latitude: 36.8550, Longitude: 28.2742},
		{Name: "Milas", Latitude: 37.3167, Longitude: 27.7833},
	}},
	{City: "Muş", Latitude: 38.7433, Longitude: 41.5065, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 38.7433, Longitude: 41.5065},
		{Name: "Bulanık", Latitude: 39.0919, Longitude: 42.2669},
	}},
	{City: "Nevşehir", Latitude: 38.6244, Longitude: 34.7239, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 38.6244, Longitude: 34.7239},
		{Name: "Ürgüp", Latitude: 38.6319, Longitude: 34.9131},
	}},
	{City: "Niğde", Latitude: 37.9667, Longitude: 34.6833, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 37.9667, Longitude: 34.6833},
		{Name: "Bor", Latitude: 37.8906, Longitude: 34.5589},
	}},
	{City: "Ordu", Latitude: 40.9839, Longitude: 37.8764, Districts: []DistrictCoord{
		{Name: "Altınordu", Latitude: 40.9839, Longitude: 37.8764},
		{Name: "Ünye", Latitude: 41.1269, Longitude: 37.2828},
		{Name: "Fatsa", Latitude: 41.0281, Longitude: 37.4992},
	}},
	{City: "Osmaniye", Latitude: 37.0742, Longitude: 36.2478, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 37.0742, Longitude: 36.2478},
		{Name: "Kadirli", Latitude: 37.3739, Longitude: 36.0961},
	}},
	{City: "Rize", Latitude: 41.0201, Longitude: 40.5234, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 41.0201, Longitude: 40.5234},
		{Name: "Çayeli", Latitude: 41.0917, Longitude: 40.7289},
		{Name: "Ardeşen", Latitude: 41.1914, Longitude: 40.9875},
	}},
	{City: "Sakarya", Latitude: 40.7569, Longitude: 30.3783, Districts: []DistrictCoord{
		{Name: "Adapazarı", Latitude: 40.7761, Longitude: 30.4033},
		{Name: "Serdivan", Latitude: 40.7617, Longitude: 30.3522},
		{Name: "Hendek", Latitude: 40.7994, Longitude: 30.7481},
	}},
	{City: "Samsun", Latitude: 41.2867, Longitude: 36.3300, Districts: []DistrictCoord{
		{Name: "İlkadım", Latitude: 41.2867, Longitude: 36.3300},
		{Name: "Atakum", Latitude: 41.3333, Longitude: 36.2667},
		{Name: "Canik", Latitude: 41.2667, Longitude: 36.3500},
		{Name: "Bafra", Latitude: 41.5678, Longitude: 35.9069},
		{Name: "Çarşamba", Latitude: 41.1992, Longitude: 36.7219},
	}},
	{City: "Siirt", Latitude: 37.9333, Longitude: 41.9500, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 37.9333, Longitude: 41.9500},
		{Name: "Kurtalan", Latitude: 37.9267, Longitude: 41.7019},
	}},
	{City: "Sinop", Latitude: 42.0231, Longitude: 35.1531, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 42.0231, Longitude: 35.1531},
		{Name: "Boyabat", Latitude: 41.4689, Longitude: 34.7667},
	}},
	{City: "Sivas", Latitude: 39.7477, Longitude: 37.0179, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 39.7477, Longitude: 37.0179},
		{Name: "Şarkışla", Latitude: 39.3519, Longitude: 36.4106},
	}},
	{City: "Şanlıurfa", Latitude: 37.1591, Longitude: 38.7969, Districts: []DistrictCoord{
		{Name: "Haliliye", Latitude: 37.1683, Longitude: 38.7950},
		{Name: "Eyyübiye", Latitude: 37.1367, Longitude: 38.7917},
		{Name: "Karaköprü", Latitude: 37.2117, Longitude: 38.7958},
		{Name: "Siverek", Latitude: 37.7550, Longitude: 39.3167},
	}},
	{City: "Şırnak", Latitude: 37.5164, Longitude: 42.4611, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 37.5164, Longitude: 42.4611},
		{Name: "Cizre", Latitude: 37.3303, Longitude: 42.1869},
		{Name: "Silopi", Latitude: 37.2489, Longitude: 42.4703},
	}},
	{City: "Tekirdağ", Latitude: 40.9833, Longitude: 27.5167, Districts: []DistrictCoord{
		{Name: "Süleymanpaşa", Latitude: 40.9781, Longitude: 27.5117},
		{Name: "Çorlu", Latitude: 41.1592, Longitude: 27.8000},
		{Name: "Çerkezköy", Latitude: 41.2839, Longitude: 28.0003},
		{Name: "Kapaklı", Latitude: 41.3256, Longitude: 27.9736},
		{Name: "Ergene", Latitude: 41.2139, Longitude: 27.7681},
		{Name: "Malkara", Latitude: 40.8900, Longitude: 26.9011},
		{Name: "Şarköy", Latitude: 40.6139, Longitude: 27.1153},
	}},
	{City: "Tokat", Latitude: 40.3167, Longitude: 36.5500, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.3167, Longitude: 36.5500},
		{Name: "Erbaa", Latitude: 40.6689, Longitude: 36.5678},
		{Name: "Turhal", Latitude: 40.3869, Longitude: 36.0853},
	}},
	{City: "Trabzon", Latitude: 41.0015, Longitude: 39.7178, Districts: []DistrictCoord{
		{Name: "Ortahisar", Latitude: 41.0015, Longitude: 39.7178},
		{Name: "Akçaabat", Latitude: 41.0217, Longitude: 39.5697},
		{Name: "Of", Latitude: 40.9450, Longitude: 40.2683},
	}},
	{City: "Tunceli", Latitude: 39.1079, Longitude: 39.5401, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 39.1079, Longitude: 39.5401},
	}},
	{City: "Uşak", Latitude: 38.6823, Longitude: 29.4082, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 38.6823, Longitude: 29.4082},
		{Name: "Banaz", Latitude: 38.7406, Longitude: 29.7522},
	}},
	{City: "Van", Latitude: 38.4891, Longitude: 43.4089, Districts: []DistrictCoord{
		{Name: "İpekyolu", Latitude: 38.4942, Longitude: 43.3800},
		{Name: "Tuşba", Latitude: 38.5233, Longitude: 43.3683},
		{Name: "Edremit", Latitude: 38.4239, Longitude: 43.2581},
		{Name: "Erciş", Latitude: 39.0289, Longitude: 43.3592},
	}},
	{City: "Yalova", Latitude: 40.6500, Longitude: 29.2667, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 40.6500, Longitude: 29.2667},
		{Name: "Çiftlikköy", Latitude: 40.6606, Longitude: 29.3211},
	}},
	{City: "Yozgat", Latitude: 39.8181, Longitude: 34.8147, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 39.8181, Longitude: 34.8147},
		{Name: "Sorgun", Latitude: 39.8097, Longitude: 35.1864},
	}},
	{City: "Zonguldak", Latitude: 41.4564, Longitude: 31.7987, Districts: []DistrictCoord{
		{Name: "Merkez", Latitude: 41.4564, Longitude: 31.7987},
		{Name: "Karadeniz Ereğli", Latitude: 41.2819, Longitude: 31.4192},
		{Name: "Çaycuma", Latitude: 41.4258, Longitude: 32.0756},
	}},
}

// TurkeyCatalog returns all 81 Turkish provinces and their districts with coordinates.
func TurkeyCatalog() []ProvinceCatalog {
	out := make([]ProvinceCatalog, len(turkeyProvinces))
	for i, p := range turkeyProvinces {
		cp := p
		cp.Districts = append([]DistrictCoord(nil), p.Districts...)
		out[i] = cp
	}
	return out
}

// LookupBuiltinCoords checks the built-in 81-province + district catalog first.
func LookupBuiltinCoords(city, district string) (float64, float64, bool) {
	cTrim := strings.TrimSpace(city)
	dTrim := strings.TrimSpace(district)
	for _, p := range turkeyProvinces {
		if strings.EqualFold(p.City, cTrim) {
			if dTrim != "" {
				for _, d := range p.Districts {
					if strings.EqualFold(d.Name, dTrim) {
						return d.Latitude, d.Longitude, true
					}
				}
			}
			if dTrim == "" || strings.EqualFold(dTrim, "Merkez") {
				return p.Latitude, p.Longitude, true
			}
			return p.Latitude, p.Longitude, false
		}
	}
	return 0, 0, false
}

type openMeteoGeocodeResp struct {
	Results []struct {
		Name      string  `json:"name"`
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
		Admin1    string  `json:"admin1"`
		Admin2    string  `json:"admin2"`
	} `json:"results"`
}

// GeocodeLocation resolves coordinates for any Turkish province/district using built-in catalog + Open-Meteo Geocoding API.
func GeocodeLocation(ctx context.Context, city, district string) (GeocodeResult, error) {
	cTrim := strings.TrimSpace(city)
	dTrim := strings.TrimSpace(district)

	if lat, lon, exact := LookupBuiltinCoords(cTrim, dTrim); exact {
		return GeocodeResult{
			City:      cTrim,
			District:  dTrim,
			Latitude:  lat,
			Longitude: lon,
			Source:    "builtin",
		}, nil
	}

	query := dTrim
	if query == "" {
		query = cTrim
	}
	if query == "" {
		return GeocodeResult{}, fmt.Errorf("şehir veya ilçe adı giriniz")
	}

	endpoint := fmt.Sprintf(
		"https://geocoding-api.open-meteo.com/v1/search?name=%s&count=8&language=tr&countryCode=TR",
		url.QueryEscape(query),
	)
	client := &http.Client{Timeout: 6 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err == nil {
		resp, doErr := client.Do(req)
		if doErr == nil {
			defer resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				var payload openMeteoGeocodeResp
				if json.NewDecoder(resp.Body).Decode(&payload) == nil && len(payload.Results) > 0 {
					// Prefer matching province (admin1) if city was specified
					best := payload.Results[0]
					if cTrim != "" {
						for _, r := range payload.Results {
							if strings.EqualFold(r.Admin1, cTrim) || strings.Contains(strings.ToLower(r.Admin1), strings.ToLower(cTrim)) {
								best = r
								break
							}
						}
					}
					resCity := cTrim
					if resCity == "" {
						resCity = best.Admin1
						if resCity == "" {
							resCity = best.Name
						}
					}
					resDist := dTrim
					if resDist == "" && !strings.EqualFold(best.Name, resCity) {
						resDist = best.Name
					}
					return GeocodeResult{
						City:      resCity,
						District:  resDist,
						Latitude:  best.Latitude,
						Longitude: best.Longitude,
						Source:    "open-meteo-geocode",
					}, nil
				}
			}
		}
	}

	// Fallback to province center if district lookup failed offline
	if lat, lon, _ := LookupBuiltinCoords(cTrim, ""); lat != 0 && lon != 0 {
		return GeocodeResult{
			City:      cTrim,
			District:  dTrim,
			Latitude:  lat,
			Longitude: lon,
			Source:    "province-fallback",
		}, nil
	}

	return GeocodeResult{}, fmt.Errorf("konum koordinatları bulunamadı: %s %s", cTrim, dTrim)
}

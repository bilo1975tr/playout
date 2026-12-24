using System;
using System.Windows.Forms;
using System.Drawing;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Text;
using BioPlayout.Models;

namespace BioPlayout.Forms
{
    public partial class MainForm
    {
        private void LogPlayToAsRun(PlaylistItem item, DateTime start, DateTime end, string status)
        {
            if (item == null) return;

            double duration = (end - start).TotalSeconds;
            string operatorName = "YAYIN OPERATORU"; // standard session operator

            // 1. Insert into persistent SQLite DB
            _dbService.InsertAsRunLog(item.Title, item.Path, item.Category, start, end, duration, status, operatorName);

            // 2. Also write to a rolling local log file for security redundancy
            try
            {
                string logFile = Path.Combine(AppDomain.CurrentDomain.BaseDirectory, $"asrun_{DateTime.Now:yyyy-MM-dd}.log");
                string logLine = $"[{start:HH:mm:ss} - {end:HH:mm:ss}] TITLE: {item.Title} | CAT: {item.Category} | DUR: {duration:F1}s | STATUS: {status} | OP: {operatorName}\n";
                File.AppendAllText(logFile, logLine);
            }
            catch { }
        }

        private void ExportAsRunLogs(string format)
        {
            var logs = _dbService.GetAsRunLogs();
            if (logs == null || logs.Count == 0)
            {
                MessageBox.Show("Raporlanacak yayınlanmış veri kaydı bulunamadı!", "Kayıt Bulunamadı", MessageBoxButtons.OK, MessageBoxIcon.Information);
                return;
            }

            using (SaveFileDialog sfd = new SaveFileDialog())
            {
                sfd.Title = $"As-Run Raporunu Dışa Aktar ({format})";
                
                if (format == "CSV")
                {
                    sfd.Filter = "CSV Dosyası (*.csv)|*.csv";
                    sfd.FileName = $"asrun_rapor_{DateTime.Now:yyyyMMdd_HHmmss}.csv";
                }
                else if (format == "EXCEL")
                {
                    sfd.Filter = "Excel Dosyası (*.xls)|*.xls";
                    sfd.FileName = $"asrun_rapor_{DateTime.Now:yyyyMMdd_HHmmss}.xls";
                }
                else if (format == "PDF")
                {
                    sfd.Filter = "Yazdırılabilir HTML/PDF Dosyası (*.html)|*.html";
                    sfd.FileName = $"asrun_rapor_{DateTime.Now:yyyyMMdd_HHmmss}.html";
                }

                if (sfd.ShowDialog() == DialogResult.OK)
                {
                    try
                    {
                        if (format == "CSV")
                        {
                            ExportToCsv(logs, sfd.FileName);
                        }
                        else if (format == "EXCEL")
                        {
                            ExportToExcelHtml(logs, sfd.FileName);
                        }
                        else if (format == "PDF")
                        {
                            ExportToPrintableHtml(logs, sfd.FileName);
                        }

                        MessageBox.Show($"As-Run Raporu başarıyla kaydedildi:\n{Path.GetFileName(sfd.FileName)}", "Rapor Hazır", MessageBoxButtons.OK, MessageBoxIcon.Information);
                    }
                    catch (Exception ex)
                    {
                        MessageBox.Show($"Dışa aktarım hatası oluştu: {ex.Message}", "Raporlama Hatası", MessageBoxButtons.OK, MessageBoxIcon.Error);
                    }
                }
            }
        }

        private void ExportToCsv(List<Dictionary<string, object>> logs, string filePath)
        {
            StringBuilder sb = new StringBuilder();
            sb.AppendLine("ID,Baslik,Dosya Yolu,Kategori,Baslangic Zamani,Bitis Zamani,Sure (Saniye),Durum,Operator");

            foreach (var row in logs)
            {
                string title = EscapeCsvField(row["Title"]?.ToString());
                string path = EscapeCsvField(row["Path"]?.ToString());
                string cat = EscapeCsvField(row["Category"]?.ToString());
                string start = EscapeCsvField(row["StartTime"]?.ToString());
                string end = EscapeCsvField(row["EndTime"]?.ToString());
                string dur = row["DurationSeconds"]?.ToString() ?? "0";
                string status = EscapeCsvField(row["Status"]?.ToString());
                string op = EscapeCsvField(row["OperatorName"]?.ToString());

                sb.AppendLine($"{row["Id"]},{title},{path},{cat},{start},{end},{dur},{status},{op}");
            }

            File.WriteAllText(filePath, sb.ToString(), Encoding.UTF8);
        }

        private string EscapeCsvField(string? val)
        {
            if (string.IsNullOrEmpty(val)) return "";
            if (val.Contains(",") || val.Contains("\"") || val.Contains("\n"))
            {
                return "\"" + val.Replace("\"", "\"\"") + "\"";
            }
            return val;
        }

        private void ExportToExcelHtml(List<Dictionary<string, object>> logs, string filePath)
        {
            // Enterpriseler için HTML Table tabanlı Excel dosyası
            StringBuilder sb = new StringBuilder();
            sb.AppendLine("<html xmlns:o=\"urn:schemas-microsoft-com:office:office\" xmlns:x=\"urn:schemas-microsoft-com:office:excel\" xmlns=\"http://www.w3.org/TR/REC-html40\">");
            sb.AppendLine("<head><meta http-equiv=\"Content-Type\" content=\"text/html; charset=utf-8\"><!--[if gte mso 9]><xml><x:ExcelWorkbook><x:ExcelWorksheets><x:ExcelWorksheet><x:Name>As-Run Logs</x:Name><x:WorksheetOptions><x:DisplayGridlines/></x:WorksheetOptions></x:ExcelWorksheet></x:ExcelWorksheets></x:ExcelWorkbook></xml><![endif]--></head>");
            sb.AppendLine("<body style='background-color:#ffffff; font-family:Segoe UI, Arial;'>");
            sb.AppendLine("<h2>BIOPLAYOUT BROADCAST AUTOMATION - AS-RUN LOG REPORT</h2>");
            sb.AppendLine($"<p>Rapor Oluşturulma Tarihi: {DateTime.Now:dd.MM.yyyy HH:mm:ss}</p>");
            sb.AppendLine("<table border='1' cellpadding='5' cellspacing='0' style='border-collapse:collapse; font-size:11pt;'>");
            sb.AppendLine("<tr style='background-color:#2a2a2a; color:#ffffff; font-weight:bold;'>");
            sb.AppendLine("<th>ID</th><th>Başlık / Program</th><th>Kategori</th><th>Başlangıç</th><th>Bitiş</th><th>Süre (Saniye)</th><th>Durum</th><th>Operatör</th>");
            sb.AppendLine("</tr>");

            foreach (var row in logs)
            {
                sb.AppendLine("<tr>");
                sb.AppendLine($"<td>{row["Id"]}</td>");
                sb.AppendLine($"<td style='font-weight:bold;'>{row["Title"]}</td>");
                sb.AppendLine($"<td>{row["Category"]}</td>");
                sb.AppendLine($"<td>{row["StartTime"]}</td>");
                sb.AppendLine($"<td>{row["EndTime"]}</td>");
                sb.AppendLine($"<td>{Convert.ToDouble(row["DurationSeconds"]):F1}</td>");
                
                string statusColor = row["Status"].ToString() == "TAMAMLANDI" ? "#22C55E" : "#EF4444";
                sb.AppendLine($"<td style='color:{statusColor}; font-weight:bold;'>{row["Status"]}</td>");
                sb.AppendLine($"<td>{row["OperatorName"]}</td>");
                sb.AppendLine("</tr>");
            }

            sb.AppendLine("</table></body></html>");
            File.WriteAllText(filePath, sb.ToString(), Encoding.UTF8);
        }

        private void ExportToPrintableHtml(List<Dictionary<string, object>> logs, string filePath)
        {
            // Printable browser HTML layout which can be printed as PDF beautifully
            StringBuilder sb = new StringBuilder();
            sb.AppendLine("<!DOCTYPE html><html><head><meta charset='utf-8'>");
            sb.AppendLine("<title>BioPlayout - As-Run Log Raporu</title>");
            sb.AppendLine("<style>");
            sb.AppendLine("body { font-family: 'Segoe UI', Arial, sans-serif; background: #fafafa; color: #333; margin: 30px; }");
            sb.AppendLine(".header-container { border-bottom: 2px solid #333; padding-bottom: 10px; margin-bottom: 20px; }");
            sb.AppendLine("h1 { margin: 0; color: #111; font-size: 24px; }");
            sb.AppendLine(".meta-info { font-size: 13px; color: #666; margin-top: 5px; }");
            sb.AppendLine("table { width: 100%; border-collapse: collapse; margin-top: 20px; background: #fff; }");
            sb.AppendLine("th, td { padding: 10px; text-align: left; border-bottom: 1px solid #ddd; font-size: 13px; }");
            sb.AppendLine("th { background-color: #1a1a1a; color: #fff; font-weight: bold; }");
            sb.AppendLine("tr:hover { background-color: #f1f1f1; }");
            sb.AppendLine(".badge-success { background: #d4edda; color: #155724; padding: 3px 8px; border-radius: 4px; font-weight: bold; }");
            sb.AppendLine(".badge-fail { background: #f8d7da; color: #721c24; padding: 3px 8px; border-radius: 4px; font-weight: bold; }");
            sb.AppendLine("@media print { body { background: #fff; margin: 0; } .no-print { display: none; } table { page-break-inside: auto; } tr { page-break-inside: avoid; page-break-after: auto; } }");
            sb.AppendLine("</style></head><body>");

            sb.AppendLine("<div class='header-container'>");
            sb.AppendLine("<h1>BİOPLAYOUT BROADCAST OTOMASYONU</h1>");
            sb.AppendLine("<h3>RESMİ AS-RUN YAYIN RAPORU (OFFICIAL PLAYBACK JOURNAL)</h3>");
            sb.AppendLine($"<div class='meta-info'>Rapor Alma Tarihi: {DateTime.Now:dd MMMM yyyy HH:mm:ss} | Sistem: BioPlayout v8.0 Enterprise</div>");
            sb.AppendLine("</div>");

            sb.AppendLine("<button class='no-print' onclick='window.print()' style='background:#3b82f6; color:#fff; border:none; padding:8px 16px; border-radius:4px; font-weight:bold; cursor:pointer;'>YAZDIR / PDF KAYDET</button>");

            sb.AppendLine("<table><thead><tr>");
            sb.AppendLine("<th>ID</th><th>Program Başlığı / Medya Dosyası</th><th>Kategori</th><th>Yayın Başlangıcı</th><th>Yayın Bitişi</th><th>Süre (sn)</th><th>Durum</th><th>Operatör</th>");
            sb.AppendLine("</tr></thead><tbody>");

            foreach (var row in logs)
            {
                bool isSuccess = row["Status"].ToString() == "TAMAMLANDI";
                string badgeClass = isSuccess ? "badge-success" : "badge-fail";

                sb.AppendLine("<tr>");
                sb.AppendLine($"<td>{row["Id"]}</td>");
                sb.AppendLine($"<td style='font-weight:bold;'>{row["Title"]}</td>");
                sb.AppendLine($"<td>{row["Category"]}</td>");
                sb.AppendLine($"<td>{row["StartTime"]}</td>");
                sb.AppendLine($"<td>{row["EndTime"]}</td>");
                sb.AppendLine($"<td>{Convert.ToDouble(row["DurationSeconds"]):F1}</td>");
                sb.AppendLine($"<td><span class='{badgeClass}'>{row["Status"]}</span></td>");
                sb.AppendLine($"<td>{row["OperatorName"]}</td>");
                sb.AppendLine("</tr>");
            }

            sb.AppendLine("</tbody></table></body></html>");
            File.WriteAllText(filePath, sb.ToString(), Encoding.UTF8);
        }
    }
}

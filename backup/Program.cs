using System;
using System.Windows.Forms;
using BioPlayout.Forms;

namespace BioPlayout
{
    static class Program
    {
        [STAThread]
        static void Main()
        {
            Application.SetHighDpiMode(HighDpiMode.SystemAware);
            Application.EnableVisualStyles();
            Application.SetCompatibleTextRenderingDefault(false);

            // Global Hata Yakalayici
            Application.ThreadException += (s, e) => ShowError(e.Exception);
            AppDomain.CurrentDomain.UnhandledException += (s, e) => ShowError(e.ExceptionObject as Exception);

            try
            {
                Application.Run(new MainForm());
            }
            catch (Exception ex)
            {
                ShowError(ex);
            }
        }

        static void ShowError(Exception? ex)
        {
            string msg = ex != null ? ex.ToString() : "Bilinmeyen bir hata olustu.";
            MessageBox.Show("Uygulama baslatilirken bir hata olustu:\n\n" + msg, "KRITIK HATA", MessageBoxButtons.OK, MessageBoxIcon.Error);
        }
    }
}

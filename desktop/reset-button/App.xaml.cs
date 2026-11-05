using System.IO;
using System.Windows;

namespace Mika.Reset;

public partial class App : Application
{
    protected override void OnStartup(StartupEventArgs e)
    {
        base.OnStartup(e);
        if (e.Args.Length != 0 && (e.Args.Length != 2 || e.Args[0] != "--db"))
        {
            MessageBox.Show("用法：Mika.Reset.exe [--db 数据库文件路径]", "Mika RESET", MessageBoxButton.OK, MessageBoxImage.Information);
            Shutdown(1);
            return;
        }
        try
        {
            new MainWindow(e.Args.Length == 2 ? Path.GetFullPath(e.Args[1]) : DatabaseLocation.Find()).Show();
        }
        catch (Exception error)
        {
            MessageBox.Show(error.Message, "Mika RESET", MessageBoxButton.OK, MessageBoxImage.Error);
            Shutdown(1);
        }
    }
}

public static class DatabaseLocation
{
    public static string? Find()
    {
        foreach (var start in new[] { AppContext.BaseDirectory, Environment.CurrentDirectory })
        {
            for (var directory = new DirectoryInfo(start); directory != null; directory = directory.Parent)
            {
                var candidate = Path.Combine(directory.FullName, "data", "mika.sqlite");
                if (File.Exists(candidate)) return candidate;
            }
        }
        return null;
    }
}

using System.ComponentModel;
using System.IO;
using System.Windows;
using System.Windows.Media;
using System.Windows.Threading;
using Microsoft.Win32;

namespace Mika.Reset;

public partial class MainWindow : Window
{
    private readonly ResetCountdown countdown;
    private readonly DispatcherTimer timer = new() { Interval = TimeSpan.FromMilliseconds(100) };
    private string? databasePath;
    private bool working;

    public MainWindow(string? path, TimeProvider? clock = null)
    {
        countdown = new ResetCountdown(clock);
        InitializeComponent();
        SetDatabase(path);
        timer.Tick += (_, _) =>
        {
            if (countdown.Tick()) _ = ExecuteResetAsync();
            else if (countdown.IsActive) CountdownText.Text = countdown.RemainingSeconds.ToString();
        };
        Closing += OnClosing;
    }

    private void SetDatabase(string? path)
    {
        databasePath = path;
        var found = path != null && File.Exists(path);
        ResetButton.IsEnabled = found;
        DatabaseText.Text = found ? "Mika 数据库已就绪" : "请选择 Mika 数据库";
        DatabaseText.ToolTip = path;
        if (!found) StatusText.Text = "未找到数据库，请先选择 mika.sqlite";
        else StatusText.Text = "点击按钮，开始 10 秒倒计时";
    }

    private void ResetClicked(object sender, RoutedEventArgs e)
    {
        if (working || databasePath == null) return;
        StatusText.Foreground = new SolidColorBrush(Color.FromRgb(39, 39, 42));
        switch (countdown.Click())
        {
            case CountdownAction.Started:
                ChooseDatabaseButton.IsEnabled = false;
                CountdownText.Text = "10";
                CountdownText.Visibility = Visibility.Visible;
                StatusText.Text = "即将恢复所有用户的额度";
                HintText.Text = "再次点击 RESET 取消";
                timer.Start();
                break;
            case CountdownAction.Cancelled:
                timer.Stop();
                CountdownText.Visibility = Visibility.Collapsed;
                ChooseDatabaseButton.IsEnabled = true;
                StatusText.Text = "已取消，额度未作修改";
                HintText.Text = "点击按钮可重新开始倒计时";
                break;
            case CountdownAction.Execute:
                _ = ExecuteResetAsync();
                break;
        }
    }

    private async Task ExecuteResetAsync()
    {
        if (working || databasePath == null) return;
        working = true;
        timer.Stop();
        countdown.Cancel();
        ResetButton.IsEnabled = false;
        ChooseDatabaseButton.IsEnabled = false;
        CountdownText.Visibility = Visibility.Collapsed;
        StatusText.Text = "正在恢复额度…";
        HintText.Text = "请稍候";
        var targetPath = databasePath;
        try
        {
            var users = await Task.Run(() => { using var database = new QuotaDatabase(targetPath); return database.ResetAll(); });
            StatusText.Text = $"已将 {users} 位用户的额度恢复至 100%";
            StatusText.Foreground = new SolidColorBrush(Color.FromRgb(22, 115, 80));
            HintText.Text = "周额度与 5 小时额度均已恢复";
        }
        catch (Exception error)
        {
            StatusText.Text = "重置失败：" + error.Message;
            StatusText.Foreground = new SolidColorBrush(Color.FromRgb(185, 28, 28));
            HintText.Text = "检查数据库后，可点击按钮重试";
        }
        finally
        {
            working = false;
            ResetButton.IsEnabled = true;
            ChooseDatabaseButton.IsEnabled = true;
        }
    }

    private void ChooseDatabaseClicked(object sender, RoutedEventArgs e)
    {
        var picker = new OpenFileDialog { Title = "选择 Mika 数据库", Filter = "SQLite 数据库|*.sqlite;*.db|所有文件|*.*", CheckFileExists = true };
        if (databasePath != null) picker.InitialDirectory = Path.GetDirectoryName(databasePath);
        if (picker.ShowDialog(this) == true) SetDatabase(picker.FileName);
    }

    private void OnClosing(object? sender, CancelEventArgs e)
    {
        if (working) { e.Cancel = true; return; }
        timer.Stop();
        countdown.Cancel();
    }
}

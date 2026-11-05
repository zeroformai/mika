using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Windows;
using System.Windows.Controls;
using System.Windows.Media;
using System.Windows.Media.Imaging;
using System.Windows.Threading;
using Mika.Reset;

internal static class Program
{
    private static readonly string DirectoryPath = Path.Combine(Path.GetTempPath(), "mika-reset-tests-" + Guid.NewGuid().ToString("N"));

    [STAThread]
    private static int Main()
    {
        Directory.CreateDirectory(DirectoryPath);
        try
        {
            Countdown();
            Database();
            UltraDatabase();
            Rollback();
            Ui();
            Console.WriteLine("PASS all reset-button checks");
            Console.WriteLine("Evidence: " + DirectoryPath);
            return 0;
        }
        catch (Exception error) { Console.Error.WriteLine(error); return 1; }
    }

    private static void Check(bool condition, string message)
    {
        if (!condition) throw new InvalidOperationException(message);
    }

    private static void Countdown()
    {
        var clock = new FakeClock();
        var countdown = new ResetCountdown(clock);
        Check(countdown.Click() == CountdownAction.Started && countdown.RemainingSeconds == 10, "starts at ten seconds");
        clock.Advance(TimeSpan.FromMilliseconds(9900));
        Check(!countdown.Tick() && countdown.RemainingSeconds == 1, "never execute early");
        Check(countdown.Click() == CountdownAction.Cancelled && !countdown.Tick(), "second click cancels before deadline");
        countdown.Click();
        clock.Advance(TimeSpan.FromSeconds(10));
        Check(countdown.Tick() && !countdown.Tick(), "deadline executes exactly once");
        countdown.Click();
        clock.Advance(TimeSpan.FromSeconds(10));
        Check(countdown.Click() == CountdownAction.Execute, "a delayed dispatcher cannot cancel after ten seconds");
        countdown.Click();
        countdown.Cancel();
        clock.Advance(TimeSpan.FromSeconds(20));
        Check(!countdown.Tick(), "closing/cancelling disarms timer");
        Console.WriteLine("PASS monotonic ten-second countdown, cancel, restart, delayed callback, one-shot execution");
    }

    private static string Fixture(string name)
    {
        var path = Path.Combine(DirectoryPath, name + ".sqlite");
        Check(Open(path, out var handle, 6, 0) == 0, "create fixture");
        Close(handle);
        using var database = new QuotaDatabase(path);
        database.Execute("""
            PRAGMA journal_mode=WAL;
            CREATE TABLE users(id TEXT PRIMARY KEY);
            CREATE TABLE tasks(id TEXT PRIMARY KEY, user_id TEXT REFERENCES users(id));
            CREATE TABLE sessions(id TEXT PRIMARY KEY, user_id TEXT REFERENCES users(id));
            CREATE TABLE messages(id TEXT PRIMARY KEY, content TEXT);
            CREATE TABLE account_token_usage(user_id TEXT PRIMARY KEY REFERENCES users(id), total_used INTEGER, pro_used INTEGER, resets_at INTEGER);
            CREATE TABLE account_short_token_usage(user_id TEXT PRIMARY KEY REFERENCES users(id), total_used INTEGER, pro_used INTEGER, resets_at INTEGER);
            CREATE TABLE token_reservations(id TEXT PRIMARY KEY, user_id TEXT REFERENCES users(id), tokens INTEGER, pro INTEGER, resets_at INTEGER, expires_at INTEGER);
            CREATE TABLE short_token_reservations(reservation_id TEXT PRIMARY KEY REFERENCES token_reservations(id) ON DELETE CASCADE, resets_at INTEGER);
            INSERT INTO users VALUES ('alice'), ('bob'), ('unused');
            INSERT INTO tasks VALUES ('task', 'alice');
            INSERT INTO sessions VALUES ('session', 'alice');
            INSERT INTO messages VALUES ('message', 'keep this message');
            INSERT INTO account_token_usage VALUES ('alice', 30000000, 10000000, 9999999999), ('bob', 4000, 3000, 9999999999);
            INSERT INTO account_short_token_usage VALUES ('alice', 7500000, 5000000, 8888888888), ('bob', 1000, 500, 8888888888);
            INSERT INTO token_reservations VALUES ('inflight', 'alice', 500, 1, 9999999999, 9999999999);
            INSERT INTO short_token_reservations VALUES ('inflight', 8888888888);
            """);
        return path;
    }

    private static void AssertFull(QuotaDatabase database)
    {
        Check(database.Scalar("SELECT sum(total_used + pro_used) FROM account_token_usage;") == 0, "weekly usage cleared");
        Check(database.Scalar("SELECT sum(total_used + pro_used) FROM account_short_token_usage;") == 0, "five-hour usage cleared");
        Check(database.Scalar("SELECT count(*) FROM token_reservations;") == 0, "reservations cleared");
        Check(database.Scalar("SELECT count(*) FROM short_token_reservations;") == 0, "short reservations cleared");
    }

    private static void UltraDatabase()
    {
        var path = Fixture("ultra");
        using var database = new QuotaDatabase(path);
        database.Execute("ALTER TABLE account_token_usage ADD COLUMN ultra_used INTEGER NOT NULL DEFAULT 0;");
        database.Execute("ALTER TABLE account_short_token_usage ADD COLUMN ultra_used INTEGER NOT NULL DEFAULT 0;");
        database.Execute("UPDATE account_token_usage SET ultra_used = 123;");
        database.Execute("UPDATE account_short_token_usage SET ultra_used = 45;");
        database.Execute("ALTER TABLE account_token_usage ADD COLUMN code_discount_quarters INTEGER NOT NULL DEFAULT 0;");
        database.Execute("ALTER TABLE account_short_token_usage ADD COLUMN code_discount_quarters INTEGER NOT NULL DEFAULT 0;");
        database.Execute("UPDATE account_token_usage SET code_discount_quarters = 200;");
        database.Execute("UPDATE account_short_token_usage SET code_discount_quarters = 75;");
        database.Execute("ALTER TABLE account_token_usage ADD COLUMN code_discount_eighths INTEGER NOT NULL DEFAULT 0;");
        database.Execute("ALTER TABLE account_short_token_usage ADD COLUMN code_discount_eighths INTEGER NOT NULL DEFAULT 0;");
        database.Execute("UPDATE account_token_usage SET code_discount_eighths = 200;");
        database.Execute("UPDATE account_short_token_usage SET code_discount_eighths = 75;");
        Check(database.ResetAll() == 3, "reset updated database");
        AssertFull(database);
        Check(database.Scalar("SELECT sum(ultra_used) FROM account_token_usage;") == 0, "weekly Ultra usage cleared");
        Check(database.Scalar("SELECT sum(ultra_used) FROM account_short_token_usage;") == 0, "five-hour Ultra usage cleared");
        Check(database.Scalar("SELECT sum(code_discount_quarters) FROM account_token_usage;") == 0, "weekly code discount cleared");
        Check(database.Scalar("SELECT sum(code_discount_quarters) FROM account_short_token_usage;") == 0, "five-hour code discount cleared");
        Check(database.Scalar("SELECT sum(code_discount_eighths) FROM account_token_usage;") == 0, "weekly additional code discount cleared");
        Check(database.Scalar("SELECT sum(code_discount_eighths) FROM account_short_token_usage;") == 0, "five-hour additional code discount cleared");
        Console.WriteLine("PASS Ultra counters cleared in both quota periods");
    }

    private static void Database()
    {
        var path = Fixture("database");
        using var observer = new QuotaDatabase(path);
        using (var writer = new QuotaDatabase(path)) Check(writer.ResetAll() == 3, "counts all users, including unused accounts");
        AssertFull(observer);
        Check(observer.Scalar("SELECT min(resets_at) FROM account_token_usage;") == 9999999999, "weekly reset deadline preserved");
        Check(observer.Scalar("SELECT min(resets_at) FROM account_short_token_usage;") == 8888888888, "five-hour reset deadline preserved");
        Check(observer.Scalar("SELECT count(*) FROM tasks;") == 1 && observer.Scalar("SELECT count(*) FROM sessions;") == 1 && observer.Scalar("SELECT count(*) FROM messages;") == 1, "non-quota data preserved");
        observer.Execute("""
            UPDATE account_token_usage SET total_used = total_used + 100, pro_used = pro_used + 100
            WHERE (user_id, resets_at) = (SELECT user_id, resets_at FROM token_reservations WHERE id = 'inflight');
            UPDATE account_short_token_usage SET total_used = total_used + 100
            WHERE (user_id, resets_at) = (SELECT r.user_id, s.resets_at FROM token_reservations r JOIN short_token_reservations s ON s.reservation_id = r.id WHERE r.id = 'inflight');
            """);
        AssertFull(observer);
        Check(observer.ResetAll() == 3, "repeat reset is idempotent");
        var missing = Path.Combine(DirectoryPath, "missing.sqlite");
        try { using var unexpected = new QuotaDatabase(missing); throw new Exception("missing file accepted"); }
        catch (FileNotFoundException) { Check(!File.Exists(missing), "does not create a missing database"); }
        Console.WriteLine("PASS live WAL connection, all users, both periods, reservations, late settlement, repeat reset, unrelated data");
    }

    private static void Rollback()
    {
        var path = Fixture("rollback");
        using var database = new QuotaDatabase(path);
        database.Execute("CREATE TRIGGER block_reset BEFORE UPDATE ON account_short_token_usage BEGIN SELECT RAISE(ABORT, 'test rollback'); END;");
        try { database.ResetAll(); throw new Exception("failure trigger was ignored"); }
        catch (InvalidOperationException) { }
        Check(database.Scalar("SELECT total_used FROM account_token_usage WHERE user_id='alice';") == 30000000, "weekly update rolled back");
        Check(database.Scalar("SELECT count(*) FROM token_reservations;") == 1 && database.Scalar("SELECT count(*) FROM short_token_reservations;") == 1, "reservation deletes rolled back");
        database.Execute("DROP TRIGGER block_reset; DROP TABLE account_short_token_usage;");
        try { database.ResetAll(); throw new Exception("incomplete schema accepted"); }
        catch (InvalidOperationException) { }
        Check(database.Scalar("SELECT count(*) FROM token_reservations;") == 1, "schema validation did not modify quota");
        Console.WriteLine("PASS transaction rollback and wrong-schema rejection");
    }

    private static void Ui()
    {
        var path = Fixture("ui");
        _ = new Application { ShutdownMode = ShutdownMode.OnExplicitShutdown };
        var clock = new FakeClock();
        var window = new MainWindow(path, clock);
        var button = (Button)window.FindName("ResetButton");
        var status = (TextBlock)window.FindName("StatusText");
        window.Show();
        Pump();
        Render(window, "idle");
        Click(button);
        Check(((TextBlock)window.FindName("CountdownText")).Text == "10", "GUI shows countdown");
        clock.Advance(TimeSpan.FromSeconds(4));
        PumpFor(150);
        Render(window, "countdown");
        Click(button);
        Check(status.Text.Contains("已取消"), "GUI cancellation state");
        clock.Advance(TimeSpan.FromSeconds(20));
        PumpFor(150);
        using (var database = new QuotaDatabase(path)) Check(database.Scalar("SELECT count(*) FROM token_reservations;") == 1, "cancel did not touch database");
        Click(button);
        clock.Advance(TimeSpan.FromSeconds(10));
        var timeout = Stopwatch.StartNew();
        while (!status.Text.Contains("100%") && timeout.Elapsed < TimeSpan.FromSeconds(10)) PumpFor(50);
        Check(status.Text.Contains("3 位用户") && status.Text.Contains("100%"), "GUI completes actual reset");
        using (var database = new QuotaDatabase(path)) AssertFull(database);
        Render(window, "success");
        window.Close();
        var closingPath = Fixture("closing");
        var closing = new MainWindow(closingPath, clock);
        closing.Show();
        Click((Button)closing.FindName("ResetButton"));
        closing.Close();
        clock.Advance(TimeSpan.FromSeconds(20));
        PumpFor(150);
        using (var database = new QuotaDatabase(closingPath)) Check(database.Scalar("SELECT count(*) FROM token_reservations;") == 1, "closing cancels pending reset");
        Application.Current.Shutdown();
        Console.WriteLine("PASS WPF GUI countdown, second-click cancel, successful reset, close-to-cancel, rendered screenshots");
    }

    private static void Click(Button button) => button.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
    private static void Pump() => Dispatcher.CurrentDispatcher.Invoke(() => { }, DispatcherPriority.ApplicationIdle);
    private static void PumpFor(int milliseconds)
    {
        var timer = Stopwatch.StartNew();
        while (timer.ElapsedMilliseconds < milliseconds) { Pump(); Thread.Sleep(10); }
    }
    private static void Render(Window window, string name)
    {
        window.UpdateLayout();
        var bitmap = new RenderTargetBitmap((int)Math.Ceiling(window.ActualWidth), (int)Math.Ceiling(window.ActualHeight), 96, 96, PixelFormats.Pbgra32);
        bitmap.Render(window);
        var encoder = new PngBitmapEncoder();
        encoder.Frames.Add(BitmapFrame.Create(bitmap));
        using var file = File.Create(Path.Combine(DirectoryPath, name + ".png"));
        encoder.Save(file);
    }

    private sealed class FakeClock : TimeProvider
    {
        private long timestamp;
        public override long TimestampFrequency => TimeSpan.TicksPerSecond;
        public override long GetTimestamp() => timestamp;
        public void Advance(TimeSpan time) => timestamp += time.Ticks;
    }

    [DllImport("winsqlite3.dll", EntryPoint = "sqlite3_open_v2", CallingConvention = CallingConvention.Cdecl)]
    private static extern int Open([MarshalAs(UnmanagedType.LPUTF8Str)] string path, out nint database, int flags, nint vfs);
    [DllImport("winsqlite3.dll", EntryPoint = "sqlite3_close", CallingConvention = CallingConvention.Cdecl)]
    private static extern int Close(nint database);
}

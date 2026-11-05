using System.IO;
using System.Runtime.InteropServices;

namespace Mika.Reset;

// Windows ships this SQLite engine. Open read/write without CREATE: selecting
// a wrong or missing path must never create an empty replacement database.
public sealed class QuotaDatabase : IDisposable
{
    private nint handle;

    public QuotaDatabase(string path)
    {
        if (!File.Exists(path)) throw new FileNotFoundException("未找到 Mika 数据库，请选择正确的 mika.sqlite 文件。", path);
        var code = Native.Open(Path.GetFullPath(path), out handle, 2 | 0x10000, 0);
        if (code != 0)
        {
            var message = Error();
            Dispose();
            throw new InvalidOperationException(message);
        }
        Native.BusyTimeout(handle, 5000);
        try { Execute("PRAGMA foreign_keys = ON;"); }
        catch { Dispose(); throw; }
    }

    public long ResetAll()
    {
        Execute("BEGIN IMMEDIATE;");
        try
        {
            // Verify the whole schema before changing anything. A failure in
            // any statement rolls the entire reset back, including reservations.
            Execute("SELECT total_used, pro_used, resets_at FROM account_token_usage LIMIT 0;");
            Execute("SELECT total_used, pro_used, resets_at FROM account_short_token_usage LIMIT 0;");
            Execute("SELECT id, user_id, tokens, pro, resets_at, expires_at FROM token_reservations LIMIT 0;");
            Execute("SELECT reservation_id, resets_at FROM short_token_reservations LIMIT 0;");
            var users = Scalar("SELECT count(*) FROM users;");
            Execute("DELETE FROM short_token_reservations;");
            Execute("DELETE FROM token_reservations;");
            Execute("UPDATE account_token_usage SET total_used = 0, pro_used = 0;");
            Execute("UPDATE account_short_token_usage SET total_used = 0, pro_used = 0;");
            // Optional counters retain support for older databases.
            foreach (var table in new[] { "account_token_usage", "account_short_token_usage" })
                foreach (var column in new[] { "ultra_used", "code_discount_quarters", "code_discount_eighths" })
                    if (Scalar($"SELECT count(*) FROM pragma_table_info('{table}') WHERE name = '{column}';") != 0)
                        Execute($"UPDATE {table} SET {column} = 0;");
            Execute("COMMIT;");
            return users;
        }
        catch
        {
            try { Execute("ROLLBACK;"); } catch { /* Preserve the original failure. */ }
            throw;
        }
    }

    internal void Execute(string sql)
    {
        Check(Native.Exec(handle, sql, null, 0, 0));
    }

    internal long Scalar(string sql)
    {
        long result = 0;
        Native.Callback callback = (_, columns, values, _) =>
        {
            if (columns > 0) result = long.Parse(Marshal.PtrToStringUTF8(Marshal.ReadIntPtr(values)) ?? "0", System.Globalization.CultureInfo.InvariantCulture);
            return 0;
        };
        Check(Native.Exec(handle, sql, callback, 0, 0));
        GC.KeepAlive(callback);
        return result;
    }

    private void Check(int code)
    {
        if (code != 0) throw new InvalidOperationException(Error());
    }

    private string Error()
    {
        var message = handle == 0 ? "无法打开数据库。" : Marshal.PtrToStringUTF8(Native.Error(handle)) ?? "数据库操作失败。";
        return message.Contains("locked", StringComparison.OrdinalIgnoreCase) || message.Contains("busy", StringComparison.OrdinalIgnoreCase)
            ? "数据库正忙，请稍后再试。" : "数据库操作失败：" + message;
    }

    public void Dispose()
    {
        if (handle == 0) return;
        Native.Close(handle);
        handle = 0;
    }

    private static class Native
    {
        [UnmanagedFunctionPointer(CallingConvention.Cdecl)]
        internal delegate int Callback(nint context, int columns, nint values, nint names);
        [DllImport("winsqlite3.dll", EntryPoint = "sqlite3_open_v2", CallingConvention = CallingConvention.Cdecl)]
        internal static extern int Open([MarshalAs(UnmanagedType.LPUTF8Str)] string path, out nint database, int flags, nint vfs);
        [DllImport("winsqlite3.dll", EntryPoint = "sqlite3_exec", CallingConvention = CallingConvention.Cdecl)]
        internal static extern int Exec(nint database, [MarshalAs(UnmanagedType.LPUTF8Str)] string sql, Callback? callback, nint context, nint error);
        [DllImport("winsqlite3.dll", EntryPoint = "sqlite3_busy_timeout", CallingConvention = CallingConvention.Cdecl)]
        internal static extern int BusyTimeout(nint database, int milliseconds);
        [DllImport("winsqlite3.dll", EntryPoint = "sqlite3_errmsg", CallingConvention = CallingConvention.Cdecl)]
        internal static extern nint Error(nint database);
        [DllImport("winsqlite3.dll", EntryPoint = "sqlite3_close", CallingConvention = CallingConvention.Cdecl)]
        internal static extern int Close(nint database);
    }
}

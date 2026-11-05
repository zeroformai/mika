namespace Mika.Reset;

public enum CountdownAction { Started, Cancelled, Execute }

public sealed class ResetCountdown(TimeProvider? clock = null)
{
    private readonly TimeProvider clock = clock ?? TimeProvider.System;
    private long started;
    public bool IsActive { get; private set; }
    public int RemainingSeconds => IsActive
        ? Math.Clamp((int)Math.Ceiling(10 - clock.GetElapsedTime(started).TotalSeconds), 0, 10) : 0;

    public CountdownAction Click()
    {
        if (!IsActive)
        {
            started = clock.GetTimestamp();
            IsActive = true;
            return CountdownAction.Started;
        }
        var action = RemainingSeconds > 0 ? CountdownAction.Cancelled : CountdownAction.Execute;
        IsActive = false;
        return action;
    }

    public bool Tick()
    {
        if (!IsActive || RemainingSeconds > 0) return false;
        IsActive = false;
        return true;
    }

    public void Cancel() => IsActive = false;
}

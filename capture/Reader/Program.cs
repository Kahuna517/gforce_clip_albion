using System.ComponentModel;
using System.Text;
using System.Text.Json;
using GSpot.Capture;

if (!Console.IsInputRedirected || !Console.IsOutputRedirected)
    return 1;

Console.InputEncoding = Console.OutputEncoding = new UTF8Encoding(false);
string? player = Console.ReadLine();
if (string.IsNullOrWhiteSpace(player))
    return 1;

using var stop = new CancellationTokenSource();
// The pipe closes if GSpot exits, including an unexpected parent exit.
_ = Task.Run(() =>
{
    Console.ReadLine();
    stop.Cancel();
});

static void Send(object message) => Console.WriteLine(JsonSerializer.Serialize(message));

try
{
    using var source = new PacketSource(() => new KillReader(player,
        at => Send(new { type = "traffic", at }),
        (at, victim, pvpFame) => Send(new { type = "kill", at, victim, pvpFame })), AlbionPorts.Current);
    source.Refresh();
    Send(new { type = "ready", listening = source.Listening });
    long nextRefresh = Environment.TickCount64 + 1000;
    bool linked = false;
    while (!stop.IsCancellationRequested)
    {
        if (Environment.TickCount64 >= nextRefresh)
        {
            if (source.Refresh())
                Send(new { type = "sockets", listening = source.Listening });
            nextRefresh = Environment.TickCount64 + 1000;
        }
        source.Poll();
        if (source.Linked != linked)
        {
            linked = source.Linked;
            Send(new { type = "identity", linked });
        }
        stop.Token.WaitHandle.WaitOne(source.Listening ? 40 : 500);
    }
    return 0;
}
catch (Exception ex)
{
    // Do not write packet contents or raw exceptions to the parent process.
    var message = ex switch
    {
        Win32Exception => "Windows could not list Albion's UDP ports.",
        DllNotFoundException or TypeInitializationException => "Install Npcap with WinPcap API compatibility and restart GSpot.",
        InvalidOperationException when ex.Message.StartsWith("No active IPv4") => ex.Message,
        _ => "Cannot read Albion packets. Check Npcap, adapter access and your network connection."
    };
    Send(new { type = "error", message });
    return 1;
}

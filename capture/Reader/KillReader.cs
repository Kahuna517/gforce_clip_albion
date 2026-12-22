using StatisticsAnalysisTool.Combat;
using StatisticsAnalysisTool.Network;
using StatisticsAnalysisTool.PhotonPackageParser;

namespace GSpot.Capture;

internal sealed class KillReader(string player, Action<long> activity, Action<long, string> kill) : PhotonParser
{
    private long timestamp;
    private long lastActivity;
    private long? localId;
    private bool otherCharacter;

    public bool Linked => localId.HasValue;

    private static long Number(Dictionary<byte, object> fields, byte key) => fields.GetValueOrDefault(key) switch
    {
        byte b => b,
        short s => s,
        ushort u => u,
        int i => i,
        uint u => u,
        long l => l,
        _ => 0
    };

    protected override void OnResponse(byte code, short result, string message, Dictionary<byte, object> fields)
    {
        // OperationCodes.Join and JoinResponse in Statistics Analysis Tool.
        // The character's object ID can change at each zone entry.
        const int join = 2;
        if (Number(fields, 253) != join)
            return;

        localId = null;
        otherCharacter = true;
        if (result != 0 || !fields.TryGetValue(2, out var name)
            || !string.Equals(name as string, player, StringComparison.OrdinalIgnoreCase))
            return;

        otherCharacter = false;
        long id = Number(fields, 0);
        if (id > 0)
            localId = id;
    }

    public void Read(ReadOnlySpan<byte> payload, long capturedAt)
    {
        timestamp = capturedAt;
        try
        {
            ReceivePacket(payload);
        }
        catch (Exception ex) when (ex is EndOfStreamException or InvalidDataException
            or ArgumentException or OverflowException or InvalidCastException)
        {
            // Unsupported or truncated data is never a reason to save a replay.
        }
    }

    protected override void OnEvent(byte code, Dictionary<byte, object> fields)
    {
        // Albion embeds its event number in field 252 of the Photon event.
        const byte lethalField = 17, victimField = 2, killerField = 10;
        long eventId = Number(fields, 252);
        if (eventId <= 0)
            return;

        if (timestamp - lastActivity >= 1000)
        {
            lastActivity = timestamp;
            activity(timestamp);
        }

        // See Statistics Analysis Tool's DiedEvent. A KilledPlayer event by
        // itself cannot distinguish a lethal kill from a knockdown.
        if (otherCharacter || eventId != (int)EventCodes.Died || fields.GetValueOrDefault(lethalField) is not true
            || fields.GetValueOrDefault(victimField) is not string victim)
            return;

        // The Mists can replace the killer's name with "PA". Match object IDs
        // when available. That placeholder alone never identifies our player.
        string killer = fields.GetValueOrDefault(killerField) as string ?? "";
        if (string.Equals(killer, "PA", StringComparison.OrdinalIgnoreCase))
            killer = "";
        if (PlayerCombatResultResolver.Resolve(Number(fields, 1), victim, Number(fields, 9), killer, true, localId, player)
            == PlayerCombatResult.Kill)
            kill(timestamp, victim);
    }

    protected override void OnRequest(byte code, Dictionary<byte, object> fields) { }
}

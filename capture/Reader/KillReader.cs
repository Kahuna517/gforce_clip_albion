using StatisticsAnalysisTool.Combat;
using StatisticsAnalysisTool.Network;
using StatisticsAnalysisTool.PhotonPackageParser;

namespace GSpot.Capture;

internal sealed class KillReader(string player, Action<long> activity, Action<long, string, uint?> kill) : PhotonParser
{
    // Rewards precede their death notification. Allow a split across UDP
    // datagrams, but never carry a reward across a zone or a stale event.
    private const int RewardWindowMs = 1000;
    private readonly record struct FameGain(long At, long Actor, long Base, bool Premium);
    private readonly record struct KillReward(long Victim, FameGain Gain);
    private FameGain? latestGain;
    private readonly List<KillReward> rewards = [];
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
        latestGain = null;
        rewards.Clear();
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
            latestGain = null;
            rewards.Clear();
        }
    }

    private void ReadGain(Dictionary<byte, object> fields)
    {
        latestGain = null;
        long actor = Number(fields, 0), amount = Number(fields, 2);
        if (actor <= 0 || (localId.HasValue && actor != localId) || amount <= 0
            || (fields.TryGetValue(5, out var premium) && premium is not bool))
            return;
        latestGain = new FameGain(timestamp, actor, amount, premium is true);
    }

    private void MatchReward(Dictionary<byte, object> fields)
    {
        long actor = Number(fields, 0), victim = Number(fields, 1);
        var gain = latestGain;
        latestGain = null;
        if (gain is not { } earned || victim <= 0 || actor != earned.Actor
            || timestamp - earned.At is < 0 or > RewardWindowMs || Number(fields, 3) != earned.Base)
            return;

        // UpdateFame alone can also mean PvE or an assist. KilledPlayer
        // links this particular gain to the player who died.
        rewards.RemoveAll(r => timestamp - r.Gain.At > RewardWindowMs || r.Victim == victim);
        rewards.Add(new KillReward(victim, earned));
    }

    private uint? TakeReward(long killer, long victim)
    {
        int index = rewards.FindIndex(r => r.Victim == victim && r.Gain.Actor == killer);
        if (index < 0)
            return null;
        var gain = rewards[index].Gain;
        rewards.RemoveAt(index);
        if (timestamp - gain.At is < 0 or > RewardWindowMs)
            return null;

        // SAT FixPoint uses 10,000 units per fame. The personal gain is
        // before Premium. Apply its 50% once, then count whole fame.
        const long units = 10_000;
        if (gain.Base > uint.MaxValue * units)
            return null;
        long credited = gain.Base * (gain.Premium ? 3 : 2) / (2 * units);
        return credited <= uint.MaxValue ? (uint)credited : null;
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

        if (otherCharacter)
            return;
        if (eventId == (int)EventCodes.UpdateFame)
        {
            ReadGain(fields);
            return;
        }
        if (eventId == (int)EventCodes.KilledPlayer)
        {
            MatchReward(fields);
            return;
        }
        if (eventId == (int)EventCodes.KillRewardedNoFame)
        {
            latestGain = null;
            return;
        }

        // See Statistics Analysis Tool's DiedEvent. A KilledPlayer event by
        // itself cannot distinguish a lethal kill from a knockdown.
        if (eventId != (int)EventCodes.Died)
            return;
        long victimId = Number(fields, 1), killerId = Number(fields, 9);
        uint? reward = TakeReward(killerId, victimId);
        if (fields.GetValueOrDefault(lethalField) is not true
            || fields.GetValueOrDefault(victimField) is not string victim)
            return;

        // The Mists can replace the killer's name with "PA". Match object IDs
        // when available. That placeholder alone never identifies our player.
        string killer = fields.GetValueOrDefault(killerField) as string ?? "";
        if (string.Equals(killer, "PA", StringComparison.OrdinalIgnoreCase))
            killer = "";
        if (PlayerCombatResultResolver.Resolve(victimId, victim, killerId, killer, true, localId, player)
            == PlayerCombatResult.Kill)
            kill(timestamp, victim, reward);
    }

    protected override void OnRequest(byte code, Dictionary<byte, object> fields) { }
}

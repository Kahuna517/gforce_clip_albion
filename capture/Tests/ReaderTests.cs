using System.Buffers.Binary;
using System.Text;
using StatisticsAnalysisTool.Network;
using Xunit;

namespace GSpot.Capture.Tests;

public sealed class ReaderTests
{
    private const long At = 1_798_000_000_000;
    private readonly List<long> activity = [];
    private readonly List<(long, string)> kills = [];
    private readonly List<uint?> rewards = [];
    private readonly KillReader reader;

    public ReaderTests()
    {
        reader = new KillReader("Kahuna", activity.Add, (at, victim, fame) =>
        {
            kills.Add((at, victim));
            rewards.Add(fame);
        });
    }

    // Synthetic Photon SendReliable event. The field positions and types
    // are intentionally independent of the production mapping.
    private static byte[] Death(string killer = "Kahuna", string victim = "Opponent",
        bool? lethal = true, EventCodes code = EventCodes.Died, byte killerId = 0, byte victimId = 0)
    {
        byte[] opponent = Encoding.UTF8.GetBytes(victim);
        byte[] actor = Encoding.UTF8.GetBytes(killer);
        byte[] fields = [
            1, (byte)(lethal.HasValue ? 6 : 5),
            252, 4, (byte)code, (byte)((int)code >> 8),
            1, 15, victimId, 9, 15, killerId,
            2, 7, (byte)opponent.Length, ..opponent,
            10, 7, (byte)actor.Length, ..actor,
            ..(lethal.HasValue ? new byte[] { 17, (byte)(lethal.Value ? 28 : 27) } : Array.Empty<byte>())
        ];
        return Event(fields);
    }

    private static byte[] Event(byte[] fields)
    {
        byte[] packet = [
            0,1,0,1, 0,0,0,1, 0,0,0,0,
            6,0,1,0, 0,0,0,0, 0,0,0,1, 0xf3,4, ..fields
        ];
        BinaryPrimitives.WriteInt32BigEndian(packet.AsSpan(16), packet.Length - 12);
        return packet;
    }

    private static byte[] Amount(long raw)
    {
        using var buffer = new MemoryStream();
        using var writer = new BinaryWriter(buffer);
        writer.Write7BitEncodedInt64(checked(raw * 2)); // Photon positive compressed long
        return buffer.ToArray();
    }

    private static byte[] Gain(long raw, byte actor = 37, byte premium = 28)
    {
        const int code = (int)EventCodes.UpdateFame;
        return Event([
            1, (byte)(premium == 0 ? 4 : 5),
            252, 4, (byte)code, (byte)(code >> 8),
            0, 15, actor, 1, 10, ..Amount(7_000_000_000_000),
            2, 10, ..Amount(raw),
            ..(premium == 0 ? Array.Empty<byte>() : new byte[] { 5, premium })
        ]);
    }

    private static byte[] Reward(long raw, byte actor = 37, byte target = 22)
    {
        const int code = (int)EventCodes.KilledPlayer;
        return Event([
            1, 5, 252, 4, (byte)code, (byte)(code >> 8),
            0, 15, actor, 1, 15, target, 2, 7, 8, .."Opponent"u8,
            3, 10, ..Amount(raw)
        ]);
    }

    [Theory]
    [InlineData(404_340_000L, 40_434u)]
    [InlineData(470_041_088L, 47_004u)]
    [InlineData(974_160_000L, 97_416u)]
    [InlineData(999_999_999L, 99_999u)]
    [InlineData(1_000_000_000L, 100_000u)]
    [InlineData(8_000_000_000L, 800_000u)]
    public void PersonalRewardUsesBaseFameRegardlessOfPremium(long raw, uint expected)
    {
        using var source = new PacketSource(() => reader, () => [62000]);
        // Photon true, false, omitted and null. Only the base amount matters.
        foreach (byte premium in new byte[] { 28, 27, 0, 8 })
        {
            long at = At + kills.Count * 2000;
            source.ReadFrame(Frame([..Gain(raw, premium: premium), ..Reward(raw),
                ..Death(killerId: 37, victimId: 22)]), at);
            Assert.Equal((at, "Opponent"), kills[^1]);
            Assert.Equal(expected, rewards[^1]);
        }
        Assert.Equal(4, kills.Count);
    }

    [Fact]
    public void GainsMustMatchTheKillerVictimAndReward()
    {
        const long amount = 404_340_000L;
        reader.Read(Join(37), At);
        var death = Death("PA", killerId: 37, victimId: 22);
        byte[][] unrelated = [
            Gain(amount), Reward(amount), [..Gain(amount), ..Reward(amount + 1)],
            [..Gain(amount, actor: 99), ..Reward(amount)],
            [..Gain(amount), ..Reward(amount, actor: 99)],
            [..Gain(amount), ..Reward(amount, target: 99)],
            [..Gain(amount), ..Reward(0)],
            [..Gain(0), ..Reward(0)],
            [..Gain(50_000_000_000_000), ..Reward(50_000_000_000_000)]
        ];
        long at = At;
        foreach (var events in unrelated)
        {
            at += 2000;
            reader.Read(events, at);
            reader.Read(death, at + 1);
        }
        Assert.Equal(unrelated.Length, kills.Count);
        Assert.All(rewards, value => Assert.Null(value));
    }

    [Fact]
    public void NoFameNoticeSeparatesAnEarlierGainFromTheKill()
    {
        const int noFame = (int)EventCodes.KillRewardedNoFame;
        reader.Read(Gain(404_340_000), At);
        reader.Read(Event([1, 1, 252, 4, (byte)(noFame & 255), (byte)(noFame >> 8)]), At + 1);
        reader.Read(Reward(404_340_000), At + 2);
        reader.Read(Death(killerId: 37, victimId: 22), At + 3);
        Assert.Null(Assert.Single(rewards));
    }

    [Fact]
    public void GainCannotCrossAZoneKnockdownOrStaleWindow()
    {
        byte[] pair = [..Gain(404_340_000), ..Reward(404_340_000)];
        var death = Death("PA", killerId: 37, victimId: 22);
        reader.Read(Join(37), At);
        reader.Read(pair, At + 1);
        reader.Read(Join(37), At + 2);
        reader.Read(death, At + 3);
        reader.Read(pair, At + 4);
        reader.Read(Death("PA", lethal: false, killerId: 37, victimId: 22), At + 5);
        reader.Read(death, At + 6);
        reader.Read(pair, At + 7);
        reader.Read(death, At + 2000);
        Assert.Equal(3, kills.Count);
        Assert.All(rewards, value => Assert.Null(value));
    }

    [Fact]
    public void TwoAwardsAcrossDatagramsAreConsumedOncePerVictim()
    {
        reader.Read(Join(37), At);
        reader.Read(Gain(404_340_000), At + 1);
        reader.Read(Reward(404_340_000), At + 2);
        reader.Read([..Gain(974_160_000), ..Reward(974_160_000, target: 45)], At + 3);
        Assert.Empty(kills);
        reader.Read(Death("PA", "Second", killerId: 37, victimId: 45), At + 4);
        reader.Read(Death("PA", killerId: 37, victimId: 22), At + 5);
        reader.Read(Death("PA", killerId: 37, victimId: 22), At + 6);
        Assert.Equal(new uint?[] {97_416, 40_434, null}, rewards);
    }

    private static byte[] Join(byte id, string name = "Kahuna")
    {
        var player = Encoding.UTF8.GetBytes(name);
        byte[] response = [
            0,1,0,1, 0,0,0,1, 0,0,0,0,
            6,0,1,0, 0,0,0,0, 0,0,0,1, 0xf3,3,
            1,0,0,8,3, 253,4,2,0, 0,15,id, 2,7,(byte)player.Length,..player
        ];
        BinaryPrimitives.WriteInt32BigEndian(response.AsSpan(16), response.Length - 12);
        return response;
    }

    [Fact]
    public void MaskedKillerRequiresLocalZoneIdAndLethalDeath()
    {
        var masked = Death("PA", "Cerber18", killerId: 37, victimId: 22);
        reader.Read(masked, At);
        Assert.False(reader.Linked);
        reader.Read(Join(37), At + 1);
        Assert.True(reader.Linked);
        reader.Read(Death("PA", killerId: 33), At + 2);
        reader.Read(Death("PA", lethal: false, killerId: 37), At + 3);
        reader.Read(Death("PA", killerId: 37, victimId: 37), At + 4);
        reader.Read(Death("Kahuna", killerId: 33), At + 5);
        reader.Read(Death("PA"), At + 6);
        Assert.Empty(kills);
        reader.Read(masked, At + 7);
        Assert.Equal((At + 7, "Cerber18"), Assert.Single(kills));
        reader.Read(Join(54), At + 8);
        reader.Read(masked, At + 9);
        Assert.Single(kills);
        reader.Read(Death("PA", killerId: 54), At + 10);
        Assert.Equal(2, kills.Count);
    }

    [Fact]
    public void JoiningAsAnotherCharacterClearsPreviousIdentity()
    {
        reader.Read(Join(37), At);
        reader.Read(Join(44, "Another"), At + 1);
        Assert.False(reader.Linked);
        reader.Read(Death("PA", killerId: 37), At + 2);
        reader.Read(Death("PA", killerId: 44), At + 3);
        reader.Read(Death(), At + 4);
        Assert.Empty(kills);
    }

    private static byte[] Frame(byte[] udp, ushort port = 62000)
    {
        byte[] frame = new byte[42 + udp.Length];
        frame[12] = 8; // IPv4
        frame[14] = 0x45;
        frame[22] = 64;
        frame[23] = 17; // UDP
        BinaryPrimitives.WriteUInt16BigEndian(frame.AsSpan(16), (ushort)(frame.Length - 14));
        BinaryPrimitives.WriteUInt16BigEndian(frame.AsSpan(34), 5056);
        BinaryPrimitives.WriteUInt16BigEndian(frame.AsSpan(36), port);
        BinaryPrimitives.WriteUInt16BigEndian(frame.AsSpan(38), (ushort)(8 + udp.Length));
        udp.CopyTo(frame, 42);
        return frame;
    }

    [Fact]
    public void OwnLethalKillPassesFromEthernetToNotification()
    {
        using var source = new PacketSource(() => reader, () => [62000]);
        source.ReadFrame(Frame(Death("kaHUNA", "Enemy42")), At);
        Assert.Equal(At, Assert.Single(activity));
        Assert.Equal((At, "Enemy42"), Assert.Single(kills));
    }

    [Fact]
    public void JoinOnNewPortBeforeRefreshLinksOnlyThatSocket()
    {
        ushort[] owned = [62000];
        using var source = new PacketSource(
            () => new KillReader("Kahuna", activity.Add, (at, victim, _) => kills.Add((at, victim))),
            () => owned);
        source.UpdatePorts();
        source.ReadFrame(Frame(Death(), 61000), At);
        Assert.Empty(activity);
        owned = [62000, 62001];
        source.ReadFrame(Frame(Join(37), 62001), At + 1);
        Assert.True(source.Linked);
        var death = Death("PA", "Cerber18", killerId: 37);
        source.ReadFrame(Frame(death, 62000), At + 2);
        Assert.Empty(kills);
        source.ReadFrame(Frame(death, 62001), At + 3);
        Assert.Equal((At + 3, "Cerber18"), Assert.Single(kills));
        owned = [62000];
        source.UpdatePorts();
        Assert.False(source.Linked);
        owned = [62000, 62001];
        source.ReadFrame(Frame(death, 62001), At + 4);
        Assert.Single(kills);
    }

    [Theory]
    [InlineData("Other", "Target", true)]
    [InlineData("Other", "Kahuna", true)]
    [InlineData("Kahuna", "Kahuna", true)]
    [InlineData("Kahuna", "@MOB_WOLF", true)]
    [InlineData("Kahuna", "", true)]
    [InlineData("Kahuna", "Target", false)]
    [InlineData("Kahuna", "Target", null)]
    public void RejectsOtherKillersDeathsMobsAndKnockdowns(string killer, string victim, bool? lethal)
    {
        reader.Read(Death(killer, victim, lethal), At);
        Assert.Single(activity);
        Assert.Empty(kills);
    }

    [Fact]
    public void RequiresDiedAndLimitsActivityToOncePerSecond()
    {
        reader.Read(Death(code: EventCodes.KilledPlayer), At);
        reader.Read(Death(code: EventCodes.Move), At + 400);
        Assert.Empty(kills);
        reader.Read([..Death(), ..Death(victim: "Another")], At + 999);
        Assert.Equal([(At + 999, "Opponent"), (At + 999, "Another")], kills);
        reader.Read(Death(code: EventCodes.Move), At + 1000);
        Assert.Equal([At, At + 1000], activity);
    }

    [Fact]
    public void TruncatedEncryptedAndMissingFieldsNeverTrigger()
    {
        var data = Death();
        reader.Read(data.AsSpan(0, data.Length - 1), At);
        data[2] = 1;
        reader.Read(data, At);
        data[2] = 0;
        data[27] = 7; // Claims more fields than are present.
        reader.Read(data, At);
        Assert.Empty(activity);
        Assert.Empty(kills);
        reader.Read(Death(), At + 1000);
        Assert.Single(kills);
    }

    [Fact]
    public void SelectsGamePortsAndFiltersByEuServerAndLocalAddress()
    {
        byte[] table = [
            3, 0, 0, 0,
            0,0,0,0, 0xea,0x60,0,0, 42,0,0,0,
            0,0,0,0, 0xea,0x61,0,0, 43,0,0,0,
            0,0,0,0, 0xea,0x62,0,0, 42,0,0,0
        ];
        ushort[] ports = AlbionPorts.OwnedPorts(table, [42]);
        Assert.Equal<ushort>([60000,60002], ports);
        string filter = PacketSource.Filter(["192.0.2.1"]);
        Assert.Contains("src net 193.169.238.0/24", filter);
        Assert.Contains("dst host 192.0.2.1", filter);
        Assert.Contains("src port 5056", filter);
        Assert.Throws<ArgumentException>(() => PacketSource.Filter([]));
    }
}

using BinaryFormat;
using BinaryFormat.EthernetFrame;
using BinaryFormat.IPv4;
using BinaryFormat.Udp;
using Libpcap;

namespace GSpot.Capture;

internal sealed class PacketSource(Func<KillReader> createReader, Func<ushort[]> gamePorts) : IDisposable
{
    private readonly List<DevicePcap> handles = [];
    private readonly Dictionary<ushort, KillReader> readers = [];
    private ushort[] ports = [];
    private bool initialized;

    // Albion Europe and Photon UDP ports from SAT's AlbionServerRegistry and
    // LibpcapPacketProvider. Port ownership is checked before decoding below.
    internal static string Filter(string[] addresses)
    {
        if (addresses.Length == 0)
            throw new ArgumentException("A local IPv4 address is required.");
        return "ip and udp and src net 193.169.238.0/24 and (src port 5055 or src port 5056 or src port 5058)"
            + " and (dst host " + string.Join(" or dst host ", addresses) + ")"
            + " and (ip[6:2] & 0x3fff = 0)";
    }

    internal void UpdatePorts()
    {
        ports = gamePorts();
        foreach (var port in readers.Keys.Except(ports).ToArray())
            readers.Remove(port);
    }

    public bool Refresh()
    {
        UpdatePorts();
        if (initialized && Listening == (ports.Length > 0))
            return false;
        initialized = true;
        CloseHandles();
        bool found = false;
        foreach (var device in Pcap.ListDevices())
        {
            if (!device.Flags.HasFlag(PcapDeviceFlags.Up) || device.Flags.HasFlag(PcapDeviceFlags.Loopback)
                || (device.Flags & PcapDeviceFlags.ConnectionStatus) == PcapDeviceFlags.ConnectionStatusDisconnected)
                continue;
            var addresses = device.Addresses.Select(item => item.Address).OfType<PcapIPv4Address>()
                .Select(ip => ip.Address.ToString()).ToArray();
            if (addresses.Length == 0)
                continue;
            found = true;
            if (ports.Length == 0)
                continue;

            var handle = Pcap.OpenDevice(device);
            handles.Add(handle);
            handle.PromiscuousMode = false;
            handle.Timeout = 50;
            handle.ImmediateMode = true;
            handle.Activate();
            if (handle.DataLink != PcapDataLink.DLT_EN10MB)
            {
                handles.Remove(handle);
                handle.Dispose();
                continue;
            }
            handle.Filter = Filter(addresses);
            handle.NonBlocking = true;
        }

        if (!found || (ports.Length > 0 && !Listening))
            throw new InvalidOperationException("No active IPv4 network adapter supports Albion capture.");
        return true;
    }

    public bool Listening => handles.Count > 0;
    public bool Linked => readers.Values.Any(reader => reader.Linked);

    public void Poll()
    {
        foreach (var handle in handles)
            handle.Dispatch(128, Receive);
    }

    private void Receive(Pcap pcap, ref Packet packet)
    {
        ReadFrame(packet.Data, new DateTimeOffset(packet.Timestamp).ToUnixTimeMilliseconds());
    }

    internal void ReadFrame(ReadOnlySpan<byte> data, long at)
    {
        var frame = new L2EthernetFrameShape();
        var ethernet = new BinaryFormatReader(data);
        if (!ethernet.TryReadL2EthernetFrame(ref frame))
            return;
        var ip = new IPv4PacketShape();
        var network = new BinaryFormatReader(frame.Payload);
        if (!network.TryReadIPv4Packet(ref ip))
            return;
        var udp = new UdpPacketShape();
        var transport = new BinaryFormatReader(ip.Payload);
        if (!transport.TryReadUdpPacket(ref udp))
            return;
        // A zone can send Join on a new socket before the next periodic
        // refresh. Check Windows immediately so we never drop that first
        // message while waiting for the old filter to be rebuilt.
        if (!ports.Contains(udp.DestinationPort))
        {
            UpdatePorts();
            if (!ports.Contains(udp.DestinationPort))
                return;
        }
        // A zone ID belongs to one game connection. Never share it between
        // sockets or retain it once that socket has closed.
        if (!readers.TryGetValue(udp.DestinationPort, out var reader))
            readers[udp.DestinationPort] = reader = createReader();
        reader.Read(udp.Payload, at);
    }

    private void CloseHandles()
    {
        foreach (var handle in handles)
            handle.Dispose();
        handles.Clear();
    }

    public void Dispose() => CloseHandles();
}

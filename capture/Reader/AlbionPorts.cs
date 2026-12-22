using System.Buffers.Binary;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;

namespace GSpot.Capture;

internal static class AlbionPorts
{
    // Windows' IPv4 UDP owner table contains a count followed by rows of
    // local address, network-order port and owning process ID (one DWORD each).
    [DllImport("iphlpapi.dll")]
    private static extern uint GetExtendedUdpTable([Out] byte[]? table, ref int size,
        bool order, uint family, int tableClass, uint reserved);

    internal static ushort[] Current()
    {
        var pids = new HashSet<int>();
        foreach (var process in Process.GetProcessesByName("Albion-Online"))
        {
            using (process)
                pids.Add(process.Id);
        }
        if (pids.Count == 0)
            return [];

        const uint ipv4 = 2, insufficientBuffer = 122;
        const int ownerPid = 1;
        int size = 0;
        byte[]? table = null;
        while (true)
        {
            uint result = GetExtendedUdpTable(table, ref size, false, ipv4, ownerPid, 0);
            if (result == 0)
                return OwnedPorts(table, pids);
            if (result != insufficientBuffer)
                throw new Win32Exception((int)result);
            table = new byte[size];
        }
    }

    internal static ushort[] OwnedPorts(ReadOnlySpan<byte> table, HashSet<int> pids)
    {
        var ports = new SortedSet<ushort>();
        int count = BinaryPrimitives.ReadInt32LittleEndian(table);
        for (int i = 0; i < count; i++)
        {
            var row = table.Slice(4 + i * 12, 12);
            if (pids.Contains(BinaryPrimitives.ReadInt32LittleEndian(row[8..])))
                ports.Add(BinaryPrimitives.ReadUInt16BigEndian(row[4..]));
        }
        return [.. ports];
    }
}

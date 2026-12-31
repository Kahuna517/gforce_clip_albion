# GSpot.Capture

This Windows x64 helper uses Npcap to detect a configured character's lethal kills in Albion Online EU. The tray app launches it with redirected pipes. It requires the .NET 10 x64 runtime and Npcap. No separate game statistics app is required.

## Build from this source

Use the .NET 10 SDK. Run these commands from the folder containing `Reader` and `Tests`. The tests use artificial frames and require no live game.

```powershell
dotnet test Tests/GSpot.Capture.Tests.csproj -c Release
dotnet publish Reader/GSpot.Capture.csproj -c Release -r win-x64 --self-contained false -p:PublishSingleFile=true -p:DebugType=None -o out
```

Place the resulting `GSpot.Capture.exe` in the `capture` folder beside `GSpot.exe`.

## Data flow

The parent sends the character name on one UTF-8 line over stdin. Closing the pipe stops the helper. The helper sends one JSON object per line over stdout. It reports startup, socket changes, the time of a decoded Albion event at most once per second, matching kill times, victim names, personal PvP fame and errors. Timestamps are Unix milliseconds.

Npcap filters by the Europe range from `AlbionServerRegistry`, UDP source ports from `LibpcapPacketProvider` and local adapter addresses. Before decoding, the reader checks that the destination port belongs to `Albion-Online.exe`. Windows supplies the port list every second and immediately when a new port appears. Without a game socket no capture handle stays open.

The parser uses event field 252 and the `DiedEvent` fields for victim ID and name (1 and 2), killer ID and name (9 and 10) and lethal flag (17). A successful `Join` response (operation 2 in field 253) supplies the local ID and character name in fields 0 and 2. Only a matching name links that ID for the current socket. The helper tells the dashboard whether the ID is linked and keeps the ID in memory only. The upstream resolver prioritizes matching IDs. The masked name `PA` alone never confirms a kill.

The optional `pvpFame` value on a kill is the personal award in whole fame. On Albion EU, the observed sequence was `UpdateFame`, `KilledPlayer`, then `Died`. The reader pairs the actor in field 0 and base award in fields 2 and 3 of the first two events respectively. The victim in `KilledPlayer` field 1 and the killer must match the lethal death. Pairs are valid for one second on the same connection and are consumed once. Zone entry clears them.

The reader divides the player's base reward in `UpdateFame` field 2 by 10,000 and keeps whole fame. It ignores the Premium flag in field 5. For example, 404,340,000 units give 40,434 PvP fame on both Premium and free accounts. GSpot does not read chat. Missing or conflicting reward evidence gives `null`. The tray app skips that kill if the player set a positive minimum. Neither a fame gain nor a kill reward by itself requests a replay.

Unsupported or encrypted data cannot confirm a kill. No packets or combat logs are saved. The helper sends nothing to the game. If the server range or event format changes, check the upstream definitions and re-run the tests.

## Source and licenses

The reader and its tests are supplied under GNU GPL version 3. See [the full license](Reader/vendor/StatisticsAnalysisTool/LICENSE). There is no warranty.

- [AlbionOnline-StatisticsAnalysis](https://github.com/Triky313/AlbionOnline-StatisticsAnalysis/tree/fbaae064d40825b677104969c14af442b9b74907) by Triky313 and contributors, revision `fbaae064d40825b677104969c14af442b9b74907`, GPL-3.0. The `Reader/vendor/StatisticsAnalysisTool` directory contains unmodified source from the upstream `src` tree and its LICENSE. It includes the Photon parser, Protocol18 decoder, receiver interface, diagnostics, event codes and combat result helpers. The GSpot integration is separate from these files.
- [Libpcap](https://github.com/Kukkimonsuta/libpcap-net) and [BinaryFormat](https://github.com/Kukkimonsuta/binaryformat) packages 0.1.5 by Lukáš Novotný, copyright 2022, [Apache License 2.0](Apache-2.0.txt). BinaryFormat includes its Network, EthernetFrame, IPv4 and Udp packages.
- [Npcap](https://npcap.com/) is installed separately. No capture driver is distributed with this reader.

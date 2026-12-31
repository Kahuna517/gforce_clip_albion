# GSpot future plan

## Save Instant Replays automatically after kills and assists

**Status on 22 December 2026** — GSpot uses Npcap and the [Statistics Analysis Tool parser](https://github.com/Triky313/AlbionOnline-StatisticsAnalysis/releases/tag/v10.1.0) for personal kills. Select **Test** to check detection without saving, then **Auto-save kills** to use the [NVIDIA app’s local capture command](https://github.com/NVIDIA/skills/blob/main/skills/nvidia-app/references/overlay-capture.md). Keep using the shortcut for assists. Optional auto-posting supports saved replays of kills, assists or both.

### Before adding assist detection

- Find an explicit, timely assist signal and check it against EU events. A nearby death or damage dealt alone is insufficient evidence of an assist. Keep game controls untouched.
- Keep the reader limited to incoming Albion EU events on the local game’s UDP ports. Recheck [Albion's current rules](https://albiononline.com/terms_and_conditions) before considering new data sources.
- Test locally with the event time, character, victim, role and event ID when available. Compare the detected events with actual fights before triggering any saves.

### Replay flow

1. Apply the player's **Minimum PvP fame per kill** to each confirmed kill. Zero leaves the filter off. On a qualifying kill, allow 20 seconds for another qualifying kill when the buffer permits. Restart the **Time to loot after the last kill** delay on a distinct qualifying follow-up and ask NVIDIA to save once. Keep the chosen delay with the replay for the suggested cut.
2. Ignore duplicate death events. Verify the completed MP4 spans the fight and keep the detected victim names with a grouped replay. Use EU event times for both markers at review.
3. Let the existing folder watcher match the MP4 against Albion EU and the selected Discord channel's KillBoard card. Keep the channel's loot filter. Unmatched clips stay local.
4. Default to review with a suggested cut and editable title. With auto-post enabled before recording, a single clear match can publish on its card. A confirmed double kill reuses the same replay on both cards and tracks each Discord reply or thread separately.
5. Split Cloudinary videos over 100 MB into two playable MP4s. Validate both sizes, keep each confirmed upload on retry and post both parts together in order.

### Live check

On 31 December 2026 a live EU kill showed 40,434 base fame in Kill Details and 60,651 in chat, including a 20,217 Premium bonus. The packet reader received matching base values in the fame and player-kill events before the lethal death. Starting with v0.2.4 the filter uses 40,434 for that kill regardless of Premium status. Keep checking group fights against each player's own base fame.

The reader decoded live Albion EU events and linked Kahuna on zone entry. Restocker recorded the masked killer name `PA` in the Cerber18 fight. The reader matches the zone ID to the killer ID for masked names. Synthetic events verified masked kills, switched characters and stale IDs. Tests with simulated NVIDIA responses verified save timing, duplicate suppression and review. A real kill followed by a live NVIDIA save still needs verification.

In Preview, compare a solo kill, an assist, an unrelated nearby death, repeated notifications and a rapid multi-kill against the resulting clips. Check that the fights and aftermath are visible, duplicates are suppressed, and no uploads or Discord replies occur. Also test with Instant Replay turned off.

## Future fight explanations

Spell tracking is deferred. The checked Restocker build did not have a saved timeline of each side’s spells. For future captions, a useful record would include time, caster, target, ability and whether the record represents a cast or a hit. A hit alone cannot establish when a spell was cast. Restocker is unchanged.

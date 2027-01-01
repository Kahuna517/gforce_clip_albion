# GSpot · Albion Online EU

GSpot can ask NVIDIA to save an Instant Replay after a kill. Your usual replay shortcut still works for kills and assists. GSpot matches the recording to a KillBoard#1 card in your Discord channel. By default, you review a suggested cut and click **Share**. You can also [auto-post full replays](#auto-post-full-replays) for kills, assists or both. GSpot shares the replay on the matching card as an **unlisted YouTube link** or a **public Cloudinary MP4** in Discord’s video player. The channel's existing loot filter still applies.

## First run on Windows

1. Extract the full ZIP and keep the `capture` folder beside `GSpot.exe`. Run `GSpot.exe`. On a new profile the setup guide opens at [127.0.0.1:47816](http://127.0.0.1:47816/). Choose **English** or **Русский**. Use **Setup guide** on the dashboard to reopen it later.
2. **PC check** checks for the capture reader, .NET Runtime 10 x64, Npcap with WinPcap support, and FFmpeg. It asks NVIDIA for Instant Replay status. No recording or packet capture starts. You can continue with manual saves. FFmpeg is needed for trimming and for splitting Cloudinary uploads over 100 MB.
3. Save a sample replay, then open its folder in File Explorer. Press **Alt+D** and **Ctrl+C**. Paste the path under **Player & folder**, enter your exact Albion EU character name and choose **Check folder**. Use a folder for Albion replays only. All new MP4s directly in this folder are eligible. Earlier recordings and subfolders are ignored.
4. In the [Discord developer portal](https://discord.com/developers/applications), create a separate app. On **Bot**, enable **Message Content Intent** and generate a bot token. Keep it private.
5. Under **Installation**, use **Guild Install** with the `bot` scope. Open the install link to add the bot. In the kills channel allow **View Channel** and **Read Message History**. To share links also allow **Send Messages** and **Embed Links**. For [thread sharing](https://docs.discord.com/developers/topics/threads), add **Create Public Threads** and **Send Messages in Threads**. See [Discord’s bot setup](https://docs.discord.com/developers/quick-start/getting-started).
6. In Discord, right-click a recent KillBoard#1 EU kill card and choose **Copy Message Link**. In the guide paste the `https://discord.com/channels/…` link and your bot token. Click **Verify Discord**. Confirm that the names on the next step match the card.
7. Follow [capture setup](#save-replays-after-kills) or use your regular replay shortcut. [Video hosting](#enable-sharing) is optional. Choose **Finish** to return to the dashboard.

GSpot starts in **Preview**. Preview reads Discord and Albion to match new replays, with no uploads or posts. Record a fight and check the match before you enable sharing. Use a browser that can play your MP4 format, such as Chrome for NVIDIA AV1 recordings.

## Language and tray icon

Select **EN** or **RU** at the top right of the dashboard. The choice applies to the dashboard, browser notifications and Windows tray menu and is saved on this PC. Generated video titles, Discord posts, thread names and filenames stay the same.

You can close the browser tab while playing. GSpot keeps watching for replays. Click the mint play icon next to the clock to reopen the dashboard. If Windows hides it, check the **^** menu. Running `GSpot.exe` again also opens the dashboard.

Right-click the icon and select **Exit GSpot** to stop monitoring and close the local server. Your settings and queue stay saved for the next launch.

## Automatic updates

Starting with v0.2.0, use the signed **GSpot-Albion-EU-Quick-Start.zip**. Extract it to its own writable folder on an NTFS drive. Keep `GSpot.exe` and the `capture` folder together. If you have an older copy, exit it from the tray and extract the new ZIP once. Your existing Windows profile carries over.

GSpot checks [GitHub Releases](https://github.com/Kahuna517/gforce_clip_albion/releases) at startup and every six hours while running. **Check for updates** starts a check immediately. GitHub receives the app version and a normal download request. There is no GitHub login. The updater does not send game data, recordings or account keys.

When an update is ready, finish playing or uploading, select **Exit GSpot** from the Windows tray, then reopen `GSpot.exe`. Closing the browser alone leaves the app running. GSpot installs the downloaded files before opening the dashboard. It does not restart in the middle of a session.

GSpot verifies the GitHub download hash and checks the publisher's signature before saving the package and again at launch. Only the files shipped in the Quick Start ZIP are replaced. Keep recordings and personal notes separate from those files. If GitHub is unreachable, use GSpot normally. If verification fails, the current version stays installed. For an installation error, check free space, write access and the `capture` folder before retrying.

## Save replays after kills

Packet capture starts **Off**, including after upgrading from the screen reader. It works in Preview and when sharing is enabled. Keep the `capture` folder beside `GSpot.exe`. Only automatic detection needs [Npcap](https://npcap.com/guide/npcap-users-guide.html) and the [Windows x64 .NET 10 runtime](https://dotnet.microsoft.com/en-us/download/dotnet/10.0).

1. Confirm your character and recording folder. Under **Replay capture**, select **Test** and enter the game on Albion EU. Look for **Receiving Albion EU events**. If already playing, change zones once. Look for **Kahuna linked** (or your character’s name) before fighting in the Mists. Test detects kills without saving. Switching to Auto-save keeps the link.
2. Turn on Instant Replay in NVIDIA Overlay. Check the recording folder, duration and audio. GSpot uses the [NVIDIA app’s local server](https://github.com/NVIDIA/skills/blob/main/skills/nvidia-app/references/connection.md) at `127.0.0.1:13508`. [Saving a replay](https://github.com/NVIDIA/skills/blob/main/skills/nvidia-app/references/overlay-capture.md) requires standard MCP access or higher. Your NVIDIA settings and shortcuts stay unchanged.
3. Open **Fame & loot delay** and use **Time to loot after the last kill** to set the delay after a follow-up kill. The slider runs from 1 to 30 seconds and starts at 15. Changes apply to the next fight.
4. Select **Auto-save kills** and confirm. Keep Albion in front until the save. Switching away cancels it. If you use your shortcut and the recording covers the fight, GSpot counts that save.
5. Look for **Replay found** and the MP4 name. GSpot checks that the file is readable and spans the kill. If no such file appears within 30 seconds of the request, check the warning, Instant Replay and the recording folder. NVIDIA can include audio and desktop activity in its buffer.

**Minimum PvP fame per kill.** Enter your own minimum under **Replay capture → Fame & loot delay** and choose **Apply**. The default of **0** keeps all personal kills eligible. GSpot remembers this setting on your PC. Starting with v0.2.4, it uses your base PvP fame from game events and ignores the Premium bonus. Your saved minimum stays the same when you update. Chat can be hidden or filtered.

For example, a **100,000** minimum includes exactly 100,000 base fame. A kill worth 97,416 is skipped even if chat shows 146,124 with Premium. Each kill is checked separately. With a positive minimum, an unconfirmed reward is skipped and the dashboard explains why. **Test** shows the decision without saving. Your manual shortcut always works.

**Double kills.** On a one-minute replay, GSpot waits 20 seconds after your first qualifying kill, or longer if you chose a longer loot delay. A second qualifying kill before the save restarts the loot timer. Skipped kills do not extend the timer, but they can still be visible in the same recording. With a 12-second delay and qualifying kills 15 seconds apart, GSpot makes one save 27 seconds after the first kill. That leaves about 33 seconds of footage before the first kill. A qualifying kill after the save starts a new replay.

GSpot estimates the buffer length from the latest independent MP4. A short recording that begins where the previous save ended does not shorten that estimate. GSpot limits extra waiting on short recordings and longer kill streaks to keep about 15 seconds before the first kill when possible. Increase the NVIDIA replay length if the fight starts too close to the beginning of the video.

**Use your shortcut for assists.** The reader needs a lethal player death credited to your character. It skips knockdowns, mobs and other players’ kills. The Mists can hide the killer’s name as `PA`. GSpot uses the ID from zone entry to confirm masked kills. It cannot attribute a hidden name without a matching ID.

If the panel keeps waiting for packets while you’re in the world, check the EU server, Npcap permissions and the network adapter. A game update, different server address or unsupported packet format can prevent detection. Use the shortcut if events stop arriving.

The [Statistics Analysis Tool](https://github.com/Triky313/AlbionOnline-StatisticsAnalysis) parser runs locally in `capture\GSpot.Capture.exe`. It checks incoming Albion EU traffic on the game’s UDP ports. It saves no packets and sends nothing to the game. It uses no game pixels, game memory or key presses. The silver estimate still uses text recognition on the Discord card. Publisher approval of GSpot is unconfirmed. Review [Albion’s terms, section 13.3](https://albiononline.com/terms_and_conditions) before enabling packet capture.

GSpot remembers your selection across restarts. A failed startup check leaves capture off and shows a warning. Select **Off** to stop the reader and cancel a pending delay. Changing your character or folder turns capture off as well. **Stop sharing** only affects sharing.

## Enable sharing

Open **Video hosting** on the dashboard or **Video sharing** in the setup guide. Choose a service to see its settings. The **In use** line tells you where new uploads will go.

### Cloudinary

1. [Create a free Cloudinary account](https://cloudinary.com/users/register_free) or sign in. Copy your **Cloud name** from the dashboard.
2. Open [Settings → API Keys](https://console.cloudinary.com/app/settings/api-keys). Copy the **API key** and **API secret** from the same row. You can [generate a separate key pair](https://cloudinary.com/documentation/finding_your_credentials_tutorial) for this PC. Never share your secret or include it in screenshots.
3. In **Video hosting → Cloudinary**, enter those values and choose **Connect & use Cloudinary**. GSpot [checks the credentials](https://cloudinary.com/documentation/admin_api#ping) without uploading a replay. No Google project is needed.
4. Confirm the cloud name under **In use**. After sharing your first clip, play the video in Discord and check the file in Cloudinary's Media Library. The editable title is saved as its caption.

**Cloudinary links are public.** Anyone with a direct MP4 link can watch, download or forward the recording. Playback depends on the viewer's browser and the original video format. GSpot uses the [free plan's 100 MB per-video limit](https://cloudinary.com/pricing/compare-plans) for every Cloudinary account.

GSpot checks the size of the full recording or the cut you chose. Files up to 100 MB upload as one MP4. Above 100 MB, [FFmpeg splits the video](https://ffmpeg.org/ffmpeg-formats.html) near the middle at a frame that can start a new video. This step copies the video and audio without re-encoding. GSpot checks both files before uploading either. If the video exceeds 200 MB or either part exceeds 100 MB, choose a shorter cut in Review. GSpot leaves the original in place.

For an older recording already in Review, open **Review & trim**, choose **Full replay** and click **Share** to use the whole video. Installing this update does not publish existing reviews.

### YouTube

Open **YouTube setup guide**. Use the same Google Cloud project for every step.

1. Make sure your Google account has a [YouTube channel](https://support.google.com/youtube/answer/1646861). Create and select a [Google Cloud project](https://console.cloud.google.com/projectcreate) and enable [YouTube Data API v3](https://console.cloud.google.com/apis/library/youtube.googleapis.com).
2. In [Branding](https://console.cloud.google.com/auth/branding), choose **Get started**. Enter the app name and support email. For a personal account choose **External**. Enter your contact email, review the terms and create the app.
3. In [Audience](https://console.cloud.google.com/auth/audience), under **Test users**, choose **Add users** and save the email you use for YouTube. In [Data Access](https://console.cloud.google.com/auth/scopes), choose **Add or remove scopes**, select `https://www.googleapis.com/auth/youtube.upload` and save. [Google’s consent guide](https://developers.google.com/workspace/guides/configure-oauth-consent) explains these settings.
4. In [Clients](https://console.cloud.google.com/auth/clients), click **Create client**, select **Desktop app**, name the client and click **Create**. Download the JSON immediately. Keep it private and outside the folder you share with friends. [Google’s upload guide](https://developers.google.com/youtube/data/guides/uploading_a_video) lists the required credentials.
5. In GSpot choose **Connect YouTube**, select that JSON and sign in to your intended channel. GSpot requests upload access only. For External apps in Testing, [Google expires this access after seven days](https://developers.google.com/identity/protocols/oauth2#expiration). Use **Switch YouTube channel** to sign in again.

### Sharing and switching hosts

For trimming and splitting install [FFmpeg](https://ffmpeg.org/download.html) with the H.264 (libx264) and AAC encoders. Run `winget install --id Gyan.FFmpeg --exact` in Windows Terminal, then check `ffmpeg -version` in a new terminal and restart GSpot.

Choose **Enable sharing** when ready. Only new recordings qualify. Check your audio first. Anyone with a Cloudinary link or an [unlisted YouTube link](https://support.google.com/youtube/answer/157177) can watch and reshare the replay, including voice chat.

To switch back, choose the saved host and click **Use YouTube** or **Use Cloudinary**. Finish pending uploads or skip their retries first. A successful account change turns auto-post off and sends unfinished failed uploads back to review. Previously uploaded videos keep their links, including when you retry a Discord reply or thread.

## Change the Discord channel

**You can leave replay capture on.** Under **Discord**, use **Open channel** to check the current destination. To switch channels, choose **Change channel**.

1. If sharing is on, finish any pending shares you want to keep. Choose **Stop sharing & continue**. This turns off auto-post and skips pending replays. Original files stay on your PC and uploaded videos stay online.
2. In the new channel, right-click a KillBoard#1 EU card and select **Copy Message Link**. Paste it over the old link. GSpot reuses your saved bot token unless you open **Change bot token** and enter a new one.
3. Choose **Verify & save channel** and check the names. If verification fails, the old channel stays saved. Sharing stays off until you enable it again.
4. To resume posting, choose **Enable sharing**. If you used auto-post, open **Auto-post & replies** and turn **Auto-post without review** back on.

Use **Player & folder** to change the character or recording path. If both the old folder and the Discord card are unavailable, choose **Edit player, folder & Discord together** after the failed check. Saving a different player or folder turns capture off.

## Discord replies and threads

For Cloudinary shares, GSpot checks each public MP4 link and posts the replay in [Discord’s Media Gallery](https://docs.discord.com/developers/components/reference#media-gallery). Both parts appear in playback order in the same reply or thread. GSpot waits for Discord to report video dimensions for every part before marking the replay shared and archiving the thread. The dashboard has **Open video** for one MP4 or separate **Part 1** and **Part 2** links. YouTube shares and existing Discord messages keep their links.

**Player check at** means the video is already online. About six minutes after the Discord message was sent, GSpot checks it again. If the player is still missing, GSpot verifies the MP4 and refreshes the same bot message once. This step keeps the original link and uses no extra upload or post. The thread stays open until Discord recognizes the video. A missing or changed message needs attention.

Under **Sharing → Auto-post & replies**, **Post as a thread** applies to future manual and automatic shares. Changing the checkbox saves it immediately, even in Preview. It stays set after a restart. Previously queued shares keep their destination.

- **Unticked** (default) posts a normal Discord reply to the matching KillBoard card.
- **Ticked** puts each replay in a public **🎬 Watch replay** thread attached to its card. GSpot archives the thread and removes its own creation notice. People can still open the thread from the card.

## Auto-post full replays

1. Enable sharing and check the selected video account, the Discord destination and the audio in a sample replay. Keep only Albion replays in the watched folder.
2. Under **Sharing → Auto-post & replies**, select **Kills**, **Assists** or both. Only **Kills** is preselected. Use your NVIDIA shortcut to save assists. Automatic capture detects personal kills only.
3. Tick **Auto-post without review** and confirm. It starts off. Once enabled, it stays on across restarts and works with the dashboard closed. Adding a new event type asks for confirmation again.

GSpot shares the **entire replay with recorded audio** and uses the generated title. This includes manually saved replays. Anyone with the links can see and hear everything recorded, including background audio.

Only recordings saved after enabling their event type qualify. A single clear match posts on its card. With **Kills** enabled, a confirmed double kill posts the same replay on both KillBoard cards. Each card gets its own reply or thread. The title names both victims. If the replay needs two parts, GSpot uploads each part once and reuses both links on both cards. A retry skips confirmed uploads and completed posts.

For a double kill, both detected victims must match distinct personal kills on separate cards in the same recording. GSpot waits up to an hour from the save for both cards. If just one appears, it stays available for review. A clip with no matching card stays local. Overlapping recordings, mixed kills and assists, and other ambiguous matches require review. Existing reviews stay manual.

Untick **Auto-post without review** to return to manual review. Unstarted automatic shares go back to review. If an upload has already started, GSpot requests cancellation and preserves its progress for a manual retry. Check your video account before retrying. Completed uploads and posts stay online. Changing video accounts or stopping sharing turns auto-post off.

## Review a fight

1. Click **Watch replay** to play a local recording in the dashboard. Once a match is ready, click **Review & trim** beside the correct kill. In Preview use **Preview cut**.
2. The gold markers show estimated EU event times. For a captured double kill, the suggested cut starts 15 seconds before the first kill and includes the saved loot time after the second, up to the end of the recording. Either card opens the same cut. A manual share goes only to the card you chose. A single kill uses its own marker. Assists and clips without a saved kill delay suggest 5 seconds after the marker.
3. Drag either green handle, or pause and use **Set start here** (`I`) and **Set end here** (`O`). Select a handle and press the arrow keys to adjust by 0.1 seconds, or Shift + arrow for one second. **Play cut** stops at your chosen end. **Suggested cut** resets the selection. **Full replay** selects the complete original.
4. Check the **Video title**. GSpot keeps both names, adds the killer's and victim's rounded item power (IP) in the same order, and includes the estimated silver value from the matched KillBoard card. You can edit the title before sharing.
5. Check the duration and Discord destination beside **Share**. Click **Share** to approve the cut and title. Changing the dashboard setting later leaves approved uploads and retries alone. Closing the player uploads nothing. Use **Skip** to dismiss the replay. You can play shared recordings locally without uploading them again.

The editor shows the full KillBoard estimate. Suggested titles round to the nearest 50,000 silver. For example, 310,581 becomes `300k silver` and 1,160,696 becomes `1.15m silver`. Amounts below 25,000 keep smaller units to avoid rounding to zero. Billions round to the nearest 0.05b. Your actual loot may differ.

GSpot uses [Windows text recognition](https://pkg.go.dev/github.com/zn-chen/sysocr) locally to read the two amounts in the card image. It checks the fame value against Albion before using the silver figure. If the image cannot be read or the numbers do not match the expected format, the editor flags the missing estimate. Check the card and enter the value in the title yourself. GSpot saves the event link in the YouTube description or in Cloudinary metadata. Existing titles stay unchanged.

GSpot leaves your original MP4 untouched. A shorter cut is re-encoded as H.264 with the first audio track, if present, in AAC. A temporary copy in `%LOCALAPPDATA%\GSpotClipAlbion\trims` is kept while an upload can resume, then removed on success or cancellation. If trimming fails, GSpot stops the upload. Selecting the full recording uses the original file.

## Remove a replay

Click **×** at the top right of a card. **Remove from queue** keeps the original MP4 on your PC. The card stays out of the queue after a rescan or restart. **Skip** still leaves a visible card.

**Remove and delete video…** shows the filename and size. **Permanently delete MP4** deletes the entire original recording, including anything outside your cut. It bypasses the Windows Recycle Bin. If the file is in use, missing or has changed, GSpot keeps the card so you can resolve the problem or remove just the card.

Both choices cancel pending work for that replay and remove its temporary cut. Wait for any active upload or Discord post to finish. Published videos and Discord posts stay online.

## Switch YouTube channels

Click **Switch YouTube channel** and choose the Google account and YouTube channel in Google's sign-in screen. This reuses the saved Desktop app JSON. GSpot cannot display the channel name with upload-only access. If Google skips the channel chooser, [check the default YouTube channel](https://support.google.com/youtube/answer/6019090). For another Gmail account, add it to [Audience → Test users](https://console.cloud.google.com/auth/audience) while the app is in Testing.

Canceling sign-in keeps the previous connection. Finish pending uploads or skip their retries before switching. Failed uploads return to review on a successful switch. Previously uploaded videos keep their original links.

## While playing

- GSpot first checks for a KillBoard post 5 minutes after each replay ends. It checks each unmatched replay every minute until it finds a match or the replay is one hour old. A service outage or rate limit can delay checks. The search still ends at one hour.
- GSpot compares the EU event time with the MP4 duration and the file’s last write time, which it treats as the end of the clip. Keep the PC clock synced and leave original files in place. The dashboard shows local time.
- When clips overlap, choosing an event removes that event from the other clips. Keep the dashboard tab open for optional browser alerts about clips awaiting review. If you have threads enabled and a card already has one before upload, GSpot returns the clip for review. To post a normal reply, untick **Post as a thread** on the dashboard before approving the clip. Tick it again for future shares.
- The watcher keeps scanning during uploads. If a connection drops or a service is temporarily unavailable, GSpot retries up to three times, waiting 15, 30 and 60 seconds or longer if the service asks. The dashboard shows the next retry time. **Skip** cancels a scheduled retry.
- If the clip needs attention, fix the reported issue and use **Retry upload**, **Retry reply** or **Retry thread**. GSpot checks which bytes YouTube received and reuses a saved video. If YouTube says the upload expired, check YouTube Studio for an existing copy first. Retrying an expired YouTube upload starts over. Cloudinary retries send the same file with the same asset ID and cannot overwrite an existing upload.
- Retries keep the choice you approved for that video. GSpot checks for the same link before posting again. It only resumes its own matching replay thread. A deleted card, a different bot or a card without exactly one matching EU event blocks posting.
- **Stop sharing** cancels pending shares and returns to preview. Already uploaded videos stay online. **Exit GSpot** in the tray menu stops monitoring. Restarting restores the previous mode and queued work. Clips saved while GSpot was closed are ignored.

Settings, API keys, tokens and the queue are protected with [Windows data protection](https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) for your Windows account in `%LOCALAPPDATA%\GSpotClipAlbion\state.dpapi`. The executable contains no account credentials.

## Build and test

Use Go 1.26, the .NET 10 SDK, PowerShell 7 and FFmpeg on Windows x64. Tests use simulated services and synthetic packets. Run under a signed-in Windows account for the encrypted storage check.

```powershell
go test ./... -count=1
go vet ./...
dotnet test capture/Tests/GSpot.Capture.Tests.csproj -c Release
.\build.ps1
```

A plain `.\build.ps1` writes a development build with updates disabled to `dist\dev`. The Quick Start ZIP adds the English and Russian `START HERE.txt`. Both ZIPs include the first-launch guide. The GUI build flag keeps the console hidden. The Windows icon resource in `cmd/gspot/icon_windows_amd64.syso` contains the dashboard logo at sizes from 16 to 256 pixels. See `README.md` inside `capture/Source.zip` for reader build instructions and licenses.

### Publish a GSpot update

Keep the private signing key outside Git and the distribution folder. Back it up securely. The copy embedded in GSpot is the public verification key. Losing the private key requires distributing a new ZIP manually to establish trust again.

1. Test the changes. Choose a higher stable version such as `v0.2.1`. Build from the project directory with the path to your existing private key.

   ```powershell
   .\build.ps1 -Version v0.2.1 -SigningKey 'D:\Private\GSpot.p8'
   ```

2. In [GitHub Releases](https://github.com/Kahuna517/gforce_clip_albion/releases/new), select the matching code and tag it with exactly the same version. Attach **only** `dist\GSpot-Albion-EU-Quick-Start.zip` as produced by the successful build. Keep the filename and ZIP intact. Recompressing can remove its signature.
3. Publish it as the latest stable release. The repository must be publicly readable for clients to see it. A commit, draft or pre-release will not update clients. To undo a bad release, rebuild the corrected code with a higher version.

The ZIP signature covers the version and the contents of all shipped files. It is checked by GSpot and is separate from Windows Authenticode signing. GitHub lists the SHA-256 digest of uploaded assets in its [release API](https://docs.github.com/en/rest/releases/releases#get-the-latest-release).

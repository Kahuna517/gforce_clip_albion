# GForce · Albion Online EU

Save an NVIDIA Instant Replay with your usual shortcut. GForce finds the KillBoard#1 card for your kill or assist and suggests a short cut around the event. **Every new match waits for you to click Share.** GForce then uploads your selection to YouTube as **unlisted** and replies to that card in Discord. Only kills already posted by KillBoard qualify, so your channel keeps its existing loot filter.

## First run on Windows

1. Extract the archive and run `gforce.exe` on your gaming PC. Leave its console window open while playing. The dashboard opens at [127.0.0.1:47816](http://127.0.0.1:47816/).
2. Paste the path to the folder where NVIDIA saves **Albion replays only**. All new MP4s directly in this folder are eligible, including `.DVR.mp4` files. Existing clips and subfolders are ignored. Check the character name, initially `Kahuna`.
3. In the [Discord developer portal](https://discord.com/developers/applications), create a separate app. On **Bot**, enable **Message Content Intent** and generate a bot token. Keep it private.
4. Under **Installation**, use **Guild Install** with the `bot` scope. Open the install link and add the bot to your server. In the kills channel, allow **View Channel**, **Read Message History**, **Send Messages** and **Embed Links**. See [Discord’s bot setup](https://docs.discord.com/developers/quick-start/getting-started).
5. In Discord, right-click a recent KillBoard#1 EU kill card and choose **Copy Message Link**. Paste the `https://discord.com/channels/…` link and your new bot token into GForce. Click **Check Discord & watch folder**. Check the names on the verified card.

GForce starts in **Preview**. Save a replay of a kill posted to the channel and check the result before enabling uploads. Preview makes read-only requests to Discord and Albion. It never uploads a clip or sends a reply. Use a browser that can play your MP4 format, such as Chrome for NVIDIA AV1 recordings.

## Enable sharing

1. In [Google Cloud](https://console.cloud.google.com/), create a project and enable [YouTube Data API v3](https://console.cloud.google.com/apis/library/youtube.googleapis.com). Configure Google Auth Platform for your account. If the audience is external and the app is in Testing, add yourself as a test user.
2. In [Clients](https://console.cloud.google.com/auth/clients), create an OAuth client of type **Desktop app** and download the JSON file. Keep it outside the project. [Google’s setup guide](https://developers.google.com/youtube/data/guides/authentication) covers the credentials.
3. In GForce click **Connect YouTube**, select the JSON file and sign in to the channel you want to use. The app requests upload access only. Google [expires test sign-ins after seven days](https://developers.google.com/identity/protocols/oauth2#expiration) for this scope. Use **Switch channel** to sign in again.
4. Trimming uses [FFmpeg](https://ffmpeg.org/download.html) with the H.264 (libx264) and AAC encoders. On a new PC, install it with `winget install --id Gyan.FFmpeg --exact` and check `ffmpeg -version` in a new terminal before starting GForce. The ZIP does not include FFmpeg.
5. Click **Enable sharing** when ready. Only new recordings qualify. [Anyone with an unlisted link can watch and reshare it](https://support.google.com/youtube/answer/157177), including recorded voice chat. Check your NVIDIA audio settings first.

## Review a fight

1. Click **Watch replay** to play a local recording in the dashboard. Once a match is ready, click **Review & trim** beside the correct kill. In Preview use **Preview cut**.
2. The gold marker estimates the kill or assist from the EU event time. The suggested cut starts 15 seconds before the marker and ends 5 seconds after it, limited by the recording. The game notification can appear a little later.
3. Drag either green handle, or pause and use **Set start here** (`I`) and **Set end here** (`O`). Select a handle and press the arrow keys to adjust by 0.1 seconds, or Shift + arrow for one second. **Play cut** stops at your chosen end. **Suggested cut** resets the selection. **Full replay** selects the complete original.
4. Check the **YouTube title**. GForce keeps both names, adds the killer's and victim's rounded item power (IP) in the same order, and includes the estimated silver value from the matched KillBoard card. You can edit the title before sharing.
5. Check the duration on **Share** and click it to approve that selection and title. Closing the player uploads nothing. Use **Skip** to dismiss the replay. Already shared recordings are available for local playback without another upload.

For example, the drycha card shows 310,581 silver, so the suggested title is `Albion Online | Kahuna vs drycha | IP 1350 vs 1116 | ~311k silver`. The amount is the card's estimate. Your actual loot may differ.

GForce uses [Windows text recognition](https://pkg.go.dev/github.com/zn-chen/sysocr) locally to read the two amounts in the card image. It checks the fame value against Albion before using the silver figure. If the image cannot be read or the numbers do not match the expected format, the editor flags the missing estimate. Check the card and enter the value in the title yourself. The description retains the EU event link. Existing YouTube titles stay unchanged.

GForce leaves your original MP4 untouched. A shorter cut is re-encoded as H.264 with the first audio track, if present, in AAC. A temporary copy in `%LOCALAPPDATA%\GForceClipAlbion\trims` is kept while an upload can resume, then removed on success or cancellation. If trimming fails, GForce stops the upload. Selecting the full recording uses the original file.

## Switch YouTube channels

Click **Switch channel** and choose the Google account and YouTube channel in Google's sign-in screen. This reuses the saved Desktop app JSON. GForce cannot display the channel name with upload-only access. If Google skips the channel chooser, [check the default YouTube channel](https://support.google.com/youtube/answer/6019090). For another Gmail account, add it to [Audience → Test users](https://console.cloud.google.com/auth/audience) while the app is in Testing.

Canceling sign-in keeps the previous connection. Finish pending uploads or skip their retries before switching. Failed uploads return to review on a successful switch. Previously uploaded videos stay on their original channel.

## While playing

- GForce gives KillBoard 10 minutes to post. It checks the actual EU event time against the MP4 duration and the file’s last write time, which it treats as the end of the clip. Keep the PC clock synced and leave original files in place. The dashboard shows local time.
- Every match needs review. When clips overlap, choosing an event removes that event from the other clips. Keep the dashboard tab open for optional browser alerts. GForce checks for missing matches every minute. The search ends one hour after the recording, even during an outage.
- The watcher keeps scanning during uploads. If a connection drops or a service is temporarily unavailable, GForce retries up to three times, waiting 15, 30 and 60 seconds or longer if the service asks. The dashboard shows the next retry time. **Skip** cancels a scheduled retry.
- If the clip needs attention, fix the reported issue and use **Retry upload** or **Retry reply**. GForce checks which bytes YouTube received and reuses a saved video. If YouTube says the upload expired, check YouTube Studio for an existing copy first. Retrying an expired upload starts over.
- Before retrying a reply GForce checks for the same link under the original post. A deleted card, a different bot or a card without exactly one matching EU event blocks the reply.
- **Stop sharing** cancels pending shares and returns to preview. Already uploaded videos stay on YouTube. Closing the console stops monitoring. Restarting restores the previous mode and queued work. Clips saved while GForce was closed are ignored.

Settings, tokens and the queue are protected with [Windows data protection](https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) for your Windows account in `%LOCALAPPDATA%\GForceClipAlbion\state.dpapi`. The executable contains no account credentials.

## Build and test

Use Go 1.26 and FFmpeg on Windows. The tests use simulated services and do not post anything. Run them under a signed-in Windows account for the encrypted storage check.

```powershell
go test ./... -count=1
go vet ./...
go build -trimpath -o dist/gforce.exe ./cmd/gforce
```

# GForce · Albion Online EU

Save an NVIDIA Instant Replay with your usual shortcut. GForce finds the KillBoard#1 card for your kill or assist, uploads the clip to YouTube as **unlisted**, and replies to that card in Discord. Only kills already posted by KillBoard qualify, so your channel keeps its existing loot filter.

## First run on Windows

1. Extract the archive and run `gforce.exe` on your gaming PC. Leave its console window open while playing. The dashboard opens at [127.0.0.1:47816](http://127.0.0.1:47816/).
2. Paste the path to the folder where NVIDIA saves **Albion replays only**. All new MP4s directly in this folder are eligible, including `.DVR.mp4` files. Existing clips and subfolders are ignored. Check the character name, initially `Kahuna`.
3. In the [Discord developer portal](https://discord.com/developers/applications), create a separate app. On **Bot**, enable **Message Content Intent** and generate a bot token. Keep it private.
4. Under **Installation**, use **Guild Install** with the `bot` scope. Open the install link and add the bot to your server. In the kills channel, allow **View Channel**, **Read Message History**, **Send Messages** and **Embed Links**. See [Discord’s bot setup](https://docs.discord.com/developers/quick-start/getting-started).
5. In Discord, right-click a recent KillBoard#1 EU kill card and choose **Copy Message Link**. Paste the `https://discord.com/channels/…` link and your new bot token into GForce. Click **Check Discord & watch folder**. Check the names on the verified card.

GForce starts in **Preview**. Save a replay of a kill posted to the channel and check the result before enabling uploads. Preview makes read-only requests to Discord and Albion. It never uploads a clip or sends a reply.

## Enable sharing

1. In [Google Cloud](https://console.cloud.google.com/), create a project and enable [YouTube Data API v3](https://console.cloud.google.com/apis/library/youtube.googleapis.com). Configure Google Auth Platform for your account. If the audience is external and the app is in Testing, add yourself as a test user.
2. In [Clients](https://console.cloud.google.com/auth/clients), create an OAuth client of type **Desktop app** and download the JSON file. Keep it outside the project. [Google’s setup guide](https://developers.google.com/youtube/data/guides/authentication) covers the credentials.
3. In GForce click **Connect YouTube**, select the JSON file and sign in to the channel you want to use. The app requests upload access only. Google [expires test sign-ins after seven days](https://developers.google.com/identity/protocols/oauth2#expiration) for this scope. Use **Reconnect YouTube** if needed.
4. Click **Start sharing** when ready. Only new recordings qualify. [Anyone with an unlisted link can watch and reshare it](https://support.google.com/youtube/answer/157177), including recorded voice chat. Check your NVIDIA audio settings first.

## While playing

- GForce gives KillBoard 10 minutes to post. It checks the actual EU event time against the MP4 duration and the file’s last write time, which it treats as the end of the clip. Keep the PC clock synced and leave original files in place. The dashboard shows local time.
- One clear match shares automatically. Multiple kills or overlapping clips need a choice. Use **Play clip**, then **Share here** or **Skip**. Keep the dashboard tab open for optional browser alerts. A missing match is checked every minute for up to an hour.
- If an upload stops, use **Retry upload** to resume. **Retry reply** reuses the saved YouTube video. A deleted or changed KillBoard card blocks publication to Discord.
- **Stop sharing** cancels pending shares and returns to preview. Already uploaded videos stay on YouTube. Closing the console stops monitoring. Restarting restores the previous mode and queued work. Clips saved while GForce was closed are ignored.

Settings, tokens and the queue are protected with [Windows data protection](https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) for your Windows account in `%LOCALAPPDATA%\GForceClipAlbion\state.dpapi`. The executable contains no account credentials.

## Build and test

Use Go 1.26 on Windows. The tests use simulated services and do not post anything. Run them under a signed-in Windows account for the encrypted storage check.

```powershell
go test ./... -count=1
go vet ./...
go build -trimpath -o dist/gforce.exe ./cmd/gforce
```

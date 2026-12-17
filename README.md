<img src="site/icon.svg" alt="" width="96">

# Transmissionist

A modern sign-in for [Transmission](https://transmissionbt.com/) on a Synology NAS (DSM 7), with the [Transmissionic](https://github.com/dtheofilopoulos/Transmissionic) web UI behind it, and subtitle sorting for Radarr and Sonarr.

* **One sign-in page, one port.** `http://` and `https://` both work on port 9092; HTTPS uses your QuickConnect certificate (or any other certificate DSM has, chosen by the address you use). Sign in for 12 hours, or 30 days with "Keep me signed in".
* **No sign-in at home.** On your home network, opening the NAS by its IP address, its name, a `.local` name or your QuickConnect address, Transmission and the settings open straight away (a switch in the settings). From outside, the sign-in page is always there. Requests passed on by a proxy or tunnel on the NAS, and web pages that point a name of their own at the NAS, still get the sign-in page.
* **Other apps keep working.** Transmission apps on your phone or computer, and scripts, sign in with Transmission's own login, as before; Transmissionist checks it against the one saved in its settings. Siri Shortcuts and widgets of [NordVPN Transmission](https://github.com/dtheofilopoulos/nordvpn-transmission) keep working.
* **The web UI survives Transmission updates.** A Transmission update puts back Transmission's plain web page in its own folder. Transmissionist serves Transmissionic from its own copy instead, so nothing changes for you; the copy is kept up to date from GitHub (and **Update now** on Transmissionic's About page updates it).
* **Sign in with Face ID.** Add a passkey in the settings (Face ID, Touch ID or a security key) and sign in with it instead of the password; it's offered right in the user name field. A passkey works on the address it was added on, over https, so add it on the one you use from outside (your DDNS name, say). The NAS keeps only each passkey's public key.
* **Live updates.** Instead of every open Transmissionic asking Transmission for the whole list every few seconds, Transmissionist asks once and sends each device only what changed, as it changes: much less data and battery on a phone, and the list stays fast with thousands of torrents. If the stream stops, the app goes back to asking by itself.
* **Send to NAS.** Make a key in the settings and add torrents from your iPhone's share sheet with an Apple Shortcut (the steps are in the settings) or from any script: a magnet link, a page that has one, a .torrent file or a link to one. The key can only add torrents, and can be replaced or turned off.
* **Posters and titles.** With Radarr and Sonarr set up here, Transmissionic shows each download's poster and "The Simpsons · S38E11 · Title" or "Arrival (2016)" instead of the file name, and finished ones get a "Watch in Jellyfin" button when Jellyfin runs on the NAS. Posters are kept on the NAS for a week.
* **Disk forecast.** The download folder's free space is noted every hour, so Transmissionic can say how long it lasts at the rate it's been filling ("full in about 9 days").
* **Home and away.** Transmissionic opens on the NAS's own address at home (Synology's HTTPS name for it, `10-27-27-100.<QuickConnect ID>.direct.quickconnect.to`) and on your public address away, and moves to the other one by itself when the one in use doesn't answer (a switch in Transmissionic's settings). It stays put otherwise, so the Home Screen app stays full screen. Away, it uses a name of your own when DSM has a certificate for it and it points at your home, such as a Synology DDNS name (`<name>.synology.me`): the same address every time. Otherwise it uses Synology's name for your current public address, which changes when your provider gives you a new one. The QuickConnect ID comes from the certificate; nothing to set.
* **Notifications on your phone or computer.** When a download finishes, on every device that turned them on in Transmissionic (Settings → This device; on iPhone, from the Home Screen app, over https). With [NordVPN Transmission](https://github.com/dtheofilopoulos/nordvpn-transmission) installed, its messages (VPN lost and back, RSS, cleanup) come through Transmissionist too, so they all come from one place. Devices that had them on with NordVPN Transmission move over by themselves.
* **Subtitles in the languages you keep.** After Radarr or Sonarr imports a movie or an episode, its subtitles (next to it, or in a `Subs` folder) are named so Jellyfin and Plex match them: `Movie.el.srt`, `Movie.en.forced.srt`. The language is read from the file name and checked against the text (35 languages); words of the movie's own title don't count. Subtitles in a language you don't keep are removed, or kept and named, as you choose. Greek (Windows-1253 and ISO-8859-7), Cyrillic and other subtitles in old code pages are rewritten as UTF-8.
* **Nothing lost by mistake.** A subtitle is removed only when its language is certain: the tag in its name, or its text read clearly. One whose language can't be told is kept as `Movie.und.srt`, and a file in an encoding it can't read is left exactly as it is. For an episode, only subtitles named after that episode are touched ("Show - 1", not "Show - 10").
* **Set up by itself.** Radarr and Sonarr show in the settings only when they run on the NAS, with the address they were found at; **Add to Radarr / Add to Sonarr** puts the script under Settings → Connect, and an entry that ran the old `tag_subs.py` is switched over.
* **Takes over the old run.sh.** Its sign-in, Transmission's login and the session secret (so you stay signed in) are read from the running proxy.py, which is then stopped.
* **Safe from outside.** `http://` moves to `https://` whenever the certificate covers the address you use, and a password is never accepted over plain http. At most 5 wrong tries in 5 minutes per address, for the sign-in page and other apps alike, also when sent all at once. Before a sign-in exists, the first one can only be set from your home network, with the setup code from the package's log.

# Install

1. Add the package source in Package Center → Settings → Package Sources: `https://dtheofilopoulos.github.io/Transmissionist/index.json`, then install **Transmissionist**. The wizard asks for the sign-in and Transmission's login; leave them empty if run.sh is still running: step 2 takes them from it.
2. **The root task.** DSM's certificates can only be read by root, and the old run.sh was started as root, so one Task Scheduler task does both: it copies the certificates for Transmissionist (again every day, so a renewed one is used), and stops the old proxy after handing its settings over (sign-in, Transmission's login, and the session secret so you stay signed in). Edit the boot-up task that ran run.sh (or create **Control Panel → Task Scheduler → Create → Triggered Task → User-defined script**, user **root**, event **Boot-up**) and set its command to:

   ```
   /usr/local/libexec/transmissionist/root-helper.sh || sh /var/packages/Transmissionist/target/bin/root-helper.sh install
   ```

   Select it and click **Run** once. If the old proxy.py wasn't started as root, the task leaves it alone (a process any user could have started isn't trusted): stop it yourself with `sudo pkill -f Transmissionic/proxy.py`, and enter the sign-in (with the setup code from the log) and Transmission's login in the settings.

   The first run copies the script to `/usr/local/libexec/transmissionist`, where only root can change it, and from then on only that copy runs (at boot and every day, through a systemd timer). The package's own files can be changed by the package's user, so root never runs them again; to take a newer version of the script, read it and run the second half of the command yourself.
3. Open **Transmissionist** from the DSM main menu: its settings open in a DSM window (DSM administrators only), where you choose the sign-in. They are also at `http://<nas>:9092/transmissionist/`; there, without a sign-in yet, they open from your home network only, and setting the first sign-in asks for the setup code in Package Center → Transmissionist → View log.
4. Under Subtitles, choose the languages to keep, then **Add to Radarr** and **Add to Sonarr**.
5. Delete the old `run.sh` (it holds passwords in plain text on a shared folder), change the sign-in password and Transmission's password, and click **Done, I've cleaned up** in the settings: that also signs out every other browser, since run.sh held the key to their sessions.

# Subtitles by hand

```
/var/packages/Transmissionist/target/bin/transmissionist-subs "/volume1/Movies/Heat (1995)/Heat (1995).mkv"
```

Add `--episode` for an episode in a season folder (then only the subtitles named after that episode are touched). Radarr or Sonarr in a container: copy `transmissionist` into a folder the container sees, and set `TRANSMISSIONIST_URL=http://<nas>:9092` in its environment so the script can read the settings.

# How it works

One Go program, started by Package Center as the package's own user (no root). It answers on the port, passes signed-in requests on to Transmission with Transmission's login added, and serves Transmissionic from `var/webui`. Settings are in `var/config.json` (readable by the package only); the sign-in password is stored as a PBKDF2 hash. Headers that other programs on the NAS trust from the NAS itself are never passed on.

The root task copies DSM's certificates to `/usr/local/etc/transmissionist/certs`, owned by root and readable by the package's group, and leaves the old proxy's settings there for one hand-over (deleted a day after the proxy is gone). It writes nothing into the package's own folders.

Log: Package Center → Transmissionist → View log, or `/var/packages/Transmissionist/var/transmissionist.log`.

# Build

```
./build.sh [build-number]     # out/Transmissionist_<version>-<build>.spk
cd src && go test ./...
```

# Support

If it's useful to you, donations in Bitcoin are welcome:

`bc1qykrusqhkp6dhryfcvj2xvygavrala2yufl9a2n`

# Licence

MIT

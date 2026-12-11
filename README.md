# Transmissionist

A modern sign-in for [Transmission](https://transmissionbt.com/) on a Synology NAS (DSM 7), with the [Transmissionic](https://github.com/dtheofilopoulos/Transmissionic) web UI behind it, and subtitle sorting for Radarr and Sonarr.

* **One sign-in page, one port.** `http://` and `https://` both work on port 9092; HTTPS uses your QuickConnect certificate (or any other certificate DSM has, chosen by the address you use). Sign in for 12 hours, or 30 days with "Keep me signed in". At most 5 wrong tries in 5 minutes per address.
* **No sign-in at home.** On your home network, opening the NAS by its IP address or local name, Transmission opens straight away (a switch in the settings). From outside, the sign-in page is always there.
* **Nothing else changes.** Other Transmission apps (phone apps, scripts) use Transmission's own login as before. Siri Shortcuts and widgets of [NordVPN Transmission](https://github.com/dtheofilopoulos/nordvpn-transmission) keep working.
* **The web UI survives Transmission updates.** A Transmission update puts back Transmission's plain web page in its own folder. Transmissionist serves Transmissionic from its own copy instead, so nothing changes for you; the copy is kept up to date from GitHub (and **Update now** on Transmissionic's About page updates it).
* **Subtitles in the languages you keep.** After Radarr or Sonarr imports a movie or an episode, its subtitles (next to it, or in a `Subs` folder) are named so Jellyfin and Plex match them: `Movie.el.srt`, `Movie.en.forced.srt`. The language is read from the file name and checked against the text (35 languages). Subtitles in a language you don't keep are removed, or kept and named, as you choose. Greek, Cyrillic and other subtitles in old code pages are rewritten as UTF-8. One whose language can't be told is never removed: it's kept as `Movie.und.srt`.
* **Set up by itself.** **Add to Radarr / Add to Sonarr** puts the script under Settings → Connect; an entry that ran the old `tag_subs.py` is switched over.
* **Takes over the old run.sh.** Its sign-in, Transmission's login and the session secret (so you stay signed in) are taken over.
* **Safe by default.** From outside your home network, `http://` moves to `https://` whenever the certificate covers the address you use, and the password is never accepted over plain http. Other apps are let through only with Transmission's own login, checked by Transmissionist and counted against the same limit as the sign-in page.

# Install

1. Add the package source in Package Center → Settings → Package Sources: `https://dtheofilopoulos.github.io/Transmissionist/index.json`, then install **Transmissionist**. The wizard asks for the sign-in and Transmission's login; leave them empty if you used run.sh.
2. **The root task.** DSM's certificates can only be read by root, and the old run.sh was started as root, so one Task Scheduler task does both: it copies the certificates for Transmissionist (again every day, so a renewed one is used), and stops the old proxy after handing its settings over (sign-in, Transmission's login, and the session secret so you stay signed in). Edit the boot-up task that ran run.sh (or create **Control Panel → Task Scheduler → Create → Triggered Task → User-defined script**, user **root**, event **Boot-up**) and set its command to:

   ```
   /usr/local/libexec/transmissionist/root-helper.sh || sh /var/packages/Transmissionist/target/bin/root-helper.sh install
   ```

   Select it and click **Run** once. The first run copies the script to `/usr/local/libexec/transmissionist`, where only root can change it, and from then on only that copy runs (at boot and every day, through a systemd timer). The package's own files can be changed by the package's user, so root never runs them again; to take a newer version of the script, read it and run the second half of the command yourself.
3. Open **Transmissionist** from the DSM main menu (or `http://<nas>:9092/transmissionist/`). Without a sign-in yet, the settings page opens from your home network only, and setting the first sign-in asks for the setup code in Package Center → Transmissionist → View log.
4. Delete the old `run.sh` (it holds passwords in plain text on a shared folder), and change the sign-in password and Transmission's password.

# Subtitles by hand

```
/var/packages/Transmissionist/target/bin/transmissionist-subs "/volume1/Movies/Heat (1995)/Heat (1995).mkv"
```

Add `--episode` for an episode in a season folder (then only the subtitles named after that episode are touched). Radarr or Sonarr in a container: copy `transmissionist` into a folder the container sees, and set `TRANSMISSIONIST_URL=http://<nas>:9092` in its environment so the script can read the settings.

# How it works

One Go program, started by Package Center as the package's own user (no root). It answers on the port, passes signed-in requests on to Transmission with Transmission's login added, and serves Transmissionic from `var/webui`. Settings are in `var/config.json` (readable by the package only); the sign-in password is stored as a PBKDF2 hash. Log: `/var/packages/Transmissionist/var/transmissionist.log`.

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

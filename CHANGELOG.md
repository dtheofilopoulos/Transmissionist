# Changelog

## 1.0.1
- Notifications on phones and computers come from Transmissionist: finished downloads, and NordVPN Transmission's messages handed over to it; devices that had them on there move over by themselves. A switch and a test in the settings
- Saved passwords and API keys show as dots, with the last four characters of a key, the way saved keys look in Transmissionic; typing replaces them
- Transmissionist in the DSM main menu opens its settings in a DSM window, like other packages, for DSM administrators without another sign-in; before, it opened Transmissionic in a new tab. Choosing the first sign-in there needs no setup code
- Radarr and Sonarr show in the settings only when they run on this NAS (as a package, in Docker or on their own) or are set up already, with the address they were found at filled in

## 1.0.0
- A sign-in page for Transmission on one port (9092), for http:// and https:// alike, with HTTPS from your QuickConnect certificate (or another certificate DSM has, chosen by the address you use); sessions for 12 hours, or 30 days with "Keep me signed in"
- No sign-in at home: on your home network, opening the NAS by its IP address or local name, Transmission and the settings open straight away (a switch in the settings); from outside, the sign-in page is always there
- Safe from outside: http:// moves to https:// whenever the certificate covers the address, a password is never accepted over plain http, at most 5 wrong tries in 5 minutes per address (also for guesses sent all at once), and the first sign-in can only be set with a setup code from the package's log
- Other Transmission apps are let in with Transmission's own login, saved in Transmissionist, checked and limited like the sign-in page; Siri Shortcuts and widgets of NordVPN Transmission keep working
- Transmissionic served from Transmissionist's own copy, so a Transmission update never replaces the web UI; kept up to date from GitHub, and Update now on Transmissionic's About page updates this copy
- Subtitles for Radarr and Sonarr, replacing tag_subs.py: the languages you keep are named so Jellyfin and Plex find them (Movie.el.srt, Movie.en.forced.srt), including those in a Subs folder; other languages removed or kept named, as you choose; old code pages (Greek Windows-1253 and ISO-8859-7, Cyrillic, and others) rewritten as UTF-8
- A subtitle is removed only when its language is certain (the tag in its name, or its text read clearly); one that can't be told is kept as Movie.und.srt, and a file in an encoding it can't read is left untouched; an episode's subtitles are told apart from the next episode's ("Show - 1" and "Show - 10")
- Add to Radarr and Add to Sonarr put the script under Settings → Connect, switching over an entry that ran tag_subs.py
- Takes over the old run.sh: its sign-in, Transmission's login and the session secret (so you stay signed in), read from the running proxy.py, which is then stopped
- One root task for HTTPS and the hand-over: its first run puts a copy where only root can change it, and only that copy runs from then on, at boot and every day
- Settings page in the DSM main menu; a logo of a reception bell with a keyhole

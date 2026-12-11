# Changelog

## 1.0.0
- A sign-in page for Transmission on one port (9092), for http:// and https:// alike, with HTTPS from your QuickConnect certificate; sessions for 12 hours or 30 days, at most 5 wrong tries in 5 minutes
- No sign-in from your home network (a switch in the settings)
- Other Transmission apps are let in with Transmission's own login, checked and rate-limited like the sign-in page; Siri Shortcuts and widgets of NordVPN Transmission keep working
- Serves Transmissionic from its own copy, so a Transmission update never replaces the web UI; kept up to date from GitHub
- Subtitles for Radarr and Sonarr: the languages you keep are named so Jellyfin and Plex find them (Movie.el.srt), others removed or kept named, old code pages converted to UTF-8, and a language that can't be told is never removed
- Adds itself to Radarr and Sonarr, switching over an entry that ran tag_subs.py
- Takes over the old run.sh: its sign-in, Transmission login and sessions
- Settings page, from the DSM main menu

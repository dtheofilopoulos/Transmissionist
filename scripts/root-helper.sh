#!/bin/sh
# Transmissionist's root task. DSM 7 runs packages without root, and two
# things need it:
#   - DSM's certificates (for HTTPS) can only be read by root: copies go to
#     /usr/local/etc/transmissionist/certs, readable by the package's group;
#   - the old proxy.py, started as root by Task Scheduler, holds port 9092:
#     it is stopped, and its settings (read from the running process) are
#     handed over once.
#
# The first run installs a copy of this script owned by root in
# /usr/local/libexec/transmissionist and a systemd timer that runs that copy
# at boot and every day. Only root's copy runs from then on: the package's
# own files can be changed by the package's user, so root never runs them
# again. Task Scheduler (user root, event Boot-up):
#
#   /usr/local/libexec/transmissionist/root-helper.sh || sh /var/packages/Transmissionist/target/bin/root-helper.sh install
#
# To take a newer version of this script from the package (after reading
# it): sh /var/packages/Transmissionist/target/bin/root-helper.sh install

PKG=${TRANSMISSIONIST_PKG:-/var/packages/Transmissionist}
VAR=$PKG/var
LIBEXEC=${TRANSMISSIONIST_LIBEXEC:-/usr/local/libexec/transmissionist}
ROOTCOPY=$LIBEXEC/root-helper.sh
OUT=${TRANSMISSIONIST_ROOTDIR:-/usr/local/etc/transmissionist}
DSM_CERTS=${DSM_CERTS:-/usr/syno/etc/certificate/_archive}
SD=${SYSTEMD_DIR:-/etc/systemd/system}
UNIT=$SD/transmissionist-certs

say() { echo "[transmissionist] $*"; }

[ "$(id -u)" = 0 ] || { say "needs root"; exit 1; }

# Run from the package's folder: install root's copy, then run that.
self=$(readlink -f "$0" 2>/dev/null || echo "$0")
if [ "$self" != "$(readlink -f "$ROOTCOPY" 2>/dev/null)" ]; then
    if [ -f "$ROOTCOPY" ] && [ "$1" != install ]; then
        exec /bin/sh "$ROOTCOPY"
    fi
    case "$(stat -c '%a' "$self" 2>/dev/null)" in
        *[2367]) say "$self is writable by other users; not installing it"; exit 1 ;;
    esac
    umask 077
    mkdir -p "$LIBEXEC" && chown root:root "$LIBEXEC" && chmod 700 "$LIBEXEC" || exit 1
    cp "$self" "$ROOTCOPY.new" && chown root:root "$ROOTCOPY.new" && chmod 700 "$ROOTCOPY.new" && mv -f "$ROOTCOPY.new" "$ROOTCOPY" || exit 1
    say "installed $ROOTCOPY"
    exec /bin/sh "$ROOTCOPY"
fi

# From here on: root's own copy. It always ends with exit 0, so the task's
# fallback to the package's file never runs while this copy is there.

# Missing for a moment while Package Center upgrades it: looked at again
# after two minutes before anything is removed.
[ -f "$PKG/INFO" ] || sleep 120
if [ ! -f "$PKG/INFO" ]; then
    # The package is gone: take everything of root's away too.
    systemctl disable --now transmissionist-certs.timer >/dev/null 2>&1
    rm -f "$UNIT.timer" "$UNIT.service"
    systemctl daemon-reload >/dev/null 2>&1
    rm -rf "$OUT"
    rm -f "$ROOTCOPY"
    rmdir "$LIBEXEC" 2>/dev/null
    say "package removed; its root task cleaned up"
    exit 0
fi

GROUP=$(stat -L -c '%G' "$VAR" 2>/dev/null)
if [ -z "$GROUP" ] || [ "$GROUP" = root ]; then
    say "package folder not found"; exit 0
fi

umask 027
mkdir -p "$OUT" && chown root:"$GROUP" "$OUT" && chmod 750 "$OUT"

# 1. The old proxy.py: its settings handed over (from the running process,
#    so nothing a user could have planted in a file), then stopped.
q() { printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")"; }
found=0
for c in /proc/[0-9]*/cmdline; do
    p=${c%/cmdline}
    cmd=$(tr '\0' ' ' < "$c" 2>/dev/null)
    case "$cmd" in
        *python*Transmissionic/proxy.py*) ;;
        *) continue ;;
    esac
    # Only the one root started: any user can run a look-alike.
    [ "$(stat -c %u "$p" 2>/dev/null)" = 0 ] || continue
    found=1
    pid=${p#/proc/}
    env=$(tr '\0' '\n' < "$p/environ" 2>/dev/null)
    if [ -n "$env" ]; then
        script=$(printf '%s' "$cmd" | sed -n 's#.* \(/[^ ]*Transmissionic\)/proxy\.py.*#\1#p')
        {
            printf '%s\n' "$env" | while IFS= read -r line; do
                k=${line%%=*}; v=${line#*=}
                case "$k" in
                    LOGIN_USER|LOGIN_PASSWORD|LOGIN_SECRET|LOGIN_PORT|TRANSMISSION_USER|TRANSMISSION_PASSWORD|TRANSMISSION_URL|VPN_URL)
                        printf '%s=%s\n' "$k" "$(q "$v")" ;;
                esac
            done
            [ -n "$script" ] && printf 'IMPORTED_FROM=%s\n' "$(q "$script/run.sh")"
        } > "$OUT/import.env.new"
        chown root:"$GROUP" "$OUT/import.env.new" && chmod 640 "$OUT/import.env.new" && mv -f "$OUT/import.env.new" "$OUT/import.env"
        say "settings of the old proxy.py handed over"
    fi
    kill "$pid" 2>/dev/null && say "stopped the old proxy.py (process $pid)"
done

# The handed-over settings hold passwords: once the old proxy is gone for a
# day (Transmissionist took them within a minute), the file goes too.
if [ $found = 0 ] && [ -f "$OUT/import.env" ]; then
    find "$OUT" -maxdepth 1 -name import.env -mtime +0 -exec rm -f {} + 2>/dev/null
fi

# 2. DSM's certificates, copied for the package's group. Only when changed.
dst=$OUT/certs
mkdir -p "$dst" && chown root:"$GROUP" "$dst" && chmod 750 "$dst"
changed=0
for d in "$DSM_CERTS"/*/; do
    [ -d "$d" ] || continue
    id=$(basename "$d")
    [ -f "$d/fullchain.pem" ] && [ -f "$d/privkey.pem" ] || continue
    mkdir -p "$dst/$id" && chown root:"$GROUP" "$dst/$id" && chmod 750 "$dst/$id"
    for f in fullchain.pem privkey.pem; do
        if ! cmp -s "$d/$f" "$dst/$id/$f"; then
            cp "$d/$f" "$dst/$id/$f.new" && chown root:"$GROUP" "$dst/$id/$f.new" && chmod 640 "$dst/$id/$f.new" && mv -f "$dst/$id/$f.new" "$dst/$id/$f"
            changed=1
        fi
    done
done
for d in "$dst"/*/; do
    [ -d "$d" ] || continue
    id=$(basename "$d")
    [ -d "$DSM_CERTS/$id" ] || { rm -rf "${dst:?}/$id"; changed=1; }
done
if [ -f "$DSM_CERTS/DEFAULT" ]; then
    cp "$DSM_CERTS/DEFAULT" "$dst/DEFAULT" && chown root:"$GROUP" "$dst/DEFAULT" && chmod 640 "$dst/DEFAULT"
fi
[ $changed = 1 ] && say "certificates copied for HTTPS"

# 3. At boot and every day again, so a renewed certificate is used.
if command -v systemctl >/dev/null 2>&1 && [ -d "$SD" ]; then
    umask 022
    cat > "$UNIT.service.new" <<UNITEOF
[Unit]
Description=Transmissionist: copy DSM's certificates for HTTPS
ConditionPathExists=$ROOTCOPY

[Service]
Type=oneshot
ExecStart=/bin/sh $ROOTCOPY
UNITEOF
    cat > "$UNIT.timer.new" <<UNITEOF
[Unit]
Description=Transmissionist: copy DSM's certificates at boot and every day

[Timer]
OnBootSec=1min
OnUnitActiveSec=1d
Persistent=true

[Install]
WantedBy=timers.target
UNITEOF
    new=0
    for u in service timer; do
        if ! cmp -s "$UNIT.$u.new" "$UNIT.$u"; then mv -f "$UNIT.$u.new" "$UNIT.$u"; new=1; else rm -f "$UNIT.$u.new"; fi
    done
    if [ $new = 1 ]; then
        systemctl daemon-reload >/dev/null 2>&1
        systemctl enable --now transmissionist-certs.timer >/dev/null 2>&1 && say "certificate copy at boot and every day set up"
    fi
fi
exit 0

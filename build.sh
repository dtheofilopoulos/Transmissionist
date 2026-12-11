#!/bin/sh
# Builds out/Transmissionist_<version>-<build>.spk
#   ./build.sh [build-number]
# The latest Transmissionic web UI release goes in too (so the page works
# from the first start); WEBUI_TGZ names a file to use instead of downloading.
set -e
cd "$(dirname "$0")"
VER=$(cat VERSION)
BUILD=$(printf '%04d' "${1:-1}")
rm -rf out stage && mkdir -p out stage/pkg/bin stage/pkg/share stage/pkg/etc stage/spk
(cd src && CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags "-s -w -X main.version=$VER-$BUILD" -o ../stage/pkg/bin/transmissionist .)
cp scripts/root-helper.sh scripts/transmissionist-subs stage/pkg/bin/
chmod 755 stage/pkg/bin/transmissionist stage/pkg/bin/transmissionist-subs
chmod 750 stage/pkg/bin/root-helper.sh
if [ -n "$WEBUI_TGZ" ]; then
    cp "$WEBUI_TGZ" stage/pkg/share/webui.tar.gz
else
    TAG=$(curl -fsSI https://github.com/dtheofilopoulos/Transmissionic/releases/latest 2>/dev/null | sed -n 's#^[Ll]ocation: .*/tag/\([^[:space:]]*\).*#\1#p')
    if [ -n "$TAG" ]; then
        curl -fsSL -o stage/pkg/share/webui.tar.gz \
            "https://github.com/dtheofilopoulos/Transmissionic/releases/download/$TAG/Transmissionic-webui-$TAG.tar.gz" || rm -f stage/pkg/share/webui.tar.gz
    fi
fi
cp -r spk/ui stage/pkg/ui
cp src/web/settings.html stage/pkg/ui/index.html
cp src/web/icon.svg stage/pkg/ui/icon.svg
cp src/web/manrope.woff2 stage/pkg/ui/manrope.woff2
cp src/web/manrope-greek.woff2 stage/pkg/ui/manrope-greek.woff2
chmod 755 stage/pkg/ui/index.cgi
sed -i "s/@VERSION@/$VER-$BUILD/" stage/pkg/ui/config
cp LICENSE THIRD_PARTY_NOTICES stage/pkg/
tar -C stage/pkg --owner=0 --group=0 -czf stage/spk/package.tgz .
cp -r spk/scripts spk/conf spk/WIZARD_UIFILES spk/PACKAGE_ICON.PNG spk/PACKAGE_ICON_256.PNG LICENSE stage/spk/
SUM=$(md5sum stage/spk/package.tgz | cut -d' ' -f1)
sed -e "s/@VERSION@/$VER-$BUILD/" -e "s/@CHECKSUM@/$SUM/" spk/INFO.in > stage/spk/INFO
SPK="out/Transmissionist_$VER-$BUILD.spk"
tar -C stage/spk --owner=0 --group=0 --format=gnu -cf "$SPK" \
    INFO package.tgz scripts conf WIZARD_UIFILES PACKAGE_ICON.PNG PACKAGE_ICON_256.PNG LICENSE
echo "$SPK"

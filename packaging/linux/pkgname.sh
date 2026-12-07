# Sourced by build-packages.sh and fetch-and-publish.sh.
# pkgfile NAME FORMAT prints the file name of a Linux package of VERSION and
# ARCH, always with the plain version: backupzit-agent_0.71.2-gtawelt.1_amd64.deb,
# backupzit-agent-0.71.2-gtawelt.1-1.x86_64.rpm. tools/release, the console
# and the updater find the packages by these names.
pkgfile() {
    case ${ARCH:-amd64} in
        amd64) rpmarch=x86_64 ;;
        arm64) rpmarch=aarch64 ;;
        *) rpmarch=$ARCH ;;
    esac
    case $2 in
        deb) echo "$1_${VERSION}_${ARCH:-amd64}.deb" ;;
        rpm) echo "$1-${VERSION}-1.$rpmarch.rpm" ;;
        *) echo "pkgfile: unknown format $2" >&2; return 1 ;;
    esac
}

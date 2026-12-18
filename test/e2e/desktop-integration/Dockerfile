FROM ubuntu:24.04
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends \
    tigervnc-standalone-server tigervnc-tools x11vnc xvfb x11-apps x11-utils x11-xserver-utils xdotool \
    xfonts-base xauth openbox xterm openssl xrdp xorgxrdp dbus-x11 \
    && useradd -m -s /bin/bash desktop
COPY clipboard.py paint.py /usr/local/bin/
COPY start.sh /usr/local/bin/start-desktop
ENTRYPOINT ["/bin/sh", "/usr/local/bin/start-desktop"]

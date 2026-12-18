#!/bin/sh
set -eu
: "${DESKTOP_PASSWORD:?temporary fixture credential required}"
printf '%s\n' "$DESKTOP_PASSWORD" | tigervncpasswd -f > /tmp/vnc.passwd
chmod 600 /tmp/vnc.passwd
chown desktop /tmp/vnc.passwd
case "${BACKEND:-tiger}" in
 tiger|tiger-tls)
  set -- -SecurityTypes "${SECURITY:-VncAuth}"
  if [ "${BACKEND:-tiger}" = tiger-tls ]; then
    printf 'desktop:%s\n' "$DESKTOP_PASSWORD" | chpasswd
    runuser -u desktop -- openssl req -nodes -x509 -newkey rsa:2048 -days 1 -subj /CN=burrow.fixture.invalid -keyout /tmp/server.key -out /tmp/server.crt 2>/dev/null
    set -- -SecurityTypes X509Vnc,X509Plain -X509Key /tmp/server.key -X509Cert /tmp/server.crt -PlainUsers desktop -PAMService tigervnc
  fi
  unset DESKTOP_PASSWORD
  runuser -u desktop -- Xtigervnc :1 -geometry 1024x768 -depth 24 -rfbport 5900 -localhost no "$@" -PasswordFile /tmp/vnc.passwd -AlwaysShared -nolisten tcp &
  ;;
 x11)
  runuser -u desktop -- Xvfb :1 -screen 0 1024x768x24 -nolisten tcp &
  ;;
 xrdp|xrdp-tls10)
  if [ "$BACKEND" = xrdp-tls10 ]; then
    # Only the loopback legacy fixture needs OpenSSL 3 to allow TLS 1.0.
    sed -i -e 's/^ssl_protocols=.*/ssl_protocols=TLSv1/' \
      -e 's/^#\?tls_ciphers=.*/tls_ciphers=ECDHE-RSA-AES128-SHA:@SECLEVEL=0/' /etc/xrdp/xrdp.ini
  fi
  printf 'desktop:%s\n' "$DESKTOP_PASSWORD" | chpasswd
  usermod -aG ssl-cert xrdp
  install -o xrdp -g xrdp -d /run/xrdp
  printf 'exec openbox-session\n' > /home/desktop/.xsession
  chown desktop /home/desktop/.xsession
  unset DESKTOP_PASSWORD
  /usr/sbin/xrdp-sesman
  exec /usr/sbin/xrdp --nodaemon
  ;;
 *) exit 2 ;;
esac
unset DESKTOP_PASSWORD
export DISPLAY=:1
for i in $(seq 1 100); do
 if runuser -u desktop -- xdpyinfo >/dev/null 2>&1; then break; fi
 sleep 0.1
done
runuser -u desktop -- xsetroot -solid '#284766'
runuser -u desktop -- xterm -geometry 65x18+80+90 -title Burrow -e /bin/bash &
if [ "${BACKEND:-tiger}" = x11 ]; then
 # Xvfb has no login manager. Create the X selection window immediately.
 X11VNC_AVOID_WINDOWS=never runuser -u desktop -- x11vnc -display :1 -rfbport 5900 -rfbauth /tmp/vnc.passwd -forever -shared -noxdamage &
fi
exec runuser -u desktop -- openbox

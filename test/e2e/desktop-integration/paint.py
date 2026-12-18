"""On the disposable X server, change a solid square on every left click."""
import ctypes as c
import signal


class Attributes(c.Structure):
    _fields_ = [
        ("background_pixmap", c.c_ulong), ("background_pixel", c.c_ulong),
        ("border_pixmap", c.c_ulong), ("border_pixel", c.c_ulong),
        ("bit_gravity", c.c_int), ("win_gravity", c.c_int), ("backing_store", c.c_int),
        ("backing_planes", c.c_ulong), ("backing_pixel", c.c_ulong), ("save_under", c.c_int),
        ("event_mask", c.c_long), ("do_not_propagate_mask", c.c_long),
        ("override_redirect", c.c_int), ("colormap", c.c_ulong), ("cursor", c.c_ulong),
    ]


signal.alarm(150)
x = c.CDLL("libX11.so.6")
x.XOpenDisplay.restype = c.c_void_p
display = c.c_void_p(x.XOpenDisplay(None))
if not display:
    raise RuntimeError("no X display")
root = x.XDefaultRootWindow(display)
window = x.XCreateSimpleWindow(display, root, 0, 0, 128, 128, 0, 0, 0x00FF00)
x.XChangeWindowAttributes(display, window, 1 << 9, c.byref(Attributes(override_redirect=1)))
x.XStoreName(display, window, b"BurrowClickPaint")
# ButtonPressMask and StructureNotifyMask. The UI suite explicitly unmaps
# the marker before reusing the desktop for protocol and recording tests.
x.XSelectInput(display, window, (1 << 2) | (1 << 17))
x.XMapRaised(display, window)
x.XFlush(display)
event = (c.c_ulong * 24)()
color = 0x00FF00
while x.XNextEvent(display, event) == 0:
    kind = event[0] & 0xFFFFFFFF
    if kind == 18:
        break
    if kind == 4:
        color ^= 0x00FFFF
        x.XSetWindowBackground(display, window, color)
        x.XClearWindow(display, window)
        x.XFlush(display)

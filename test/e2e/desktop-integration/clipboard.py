"""Read/own the X11 selection inside a disposable fixture only."""
import ctypes as c
import signal
import sys

# x11vnc deliberately delays its first selection export by 15 seconds.
signal.alarm(30 if len(sys.argv) > 1 else 10)
x = c.CDLL("libX11.so.6")
x.XOpenDisplay.restype = c.c_void_p
display = c.c_void_p(x.XOpenDisplay(None))
if not display:
    sys.exit("DISPLAY unavailable")
root = x.XDefaultRootWindow(display)
window = x.XCreateSimpleWindow(display, root, 0, 0, 1, 1, 0, 0, 0)
selection, targets, utf8, string = (
    x.XInternAtom(display, name, False)
    for name in (b"CLIPBOARD", b"TARGETS", b"UTF8_STRING", b"STRING")
)
request, notify = 30, 31
# Every XEvent is a union padded to 24 machine words.
event = (c.c_ulong * 24)()
if len(sys.argv) > 1:
    x.XSetSelectionOwner(display, selection, window, 0)
    while x.XNextEvent(display, event) == 0:
        if event[0] & 0xFFFFFFFF != request:
            continue
        receiver, target, prop, stamp = event[5], event[7], event[8], event[9]
        prop = prop or target
        if target == targets:
            offered = (c.c_ulong * 3)(targets, utf8, string)
            x.XChangeProperty(display, receiver, prop, 4, 32, 0, offered, 3)
        elif target in (utf8, string):
            data = sys.argv[1].encode("utf-8" if target == utf8 else "latin-1", "replace")
            x.XChangeProperty(display, receiver, prop, target, 8, 0, data, len(data))
        else:
            prop = 0
        response = (c.c_ulong * 24)(notify, 0, 1, display.value, receiver, selection, target, prop, stamp)
        x.XSendEvent(display, receiver, False, 0, response)
        x.XFlush(display)
else:
    target = utf8
    x.XConvertSelection(display, selection, target, selection, window, 0)
    while x.XNextEvent(display, event) == 0:
        if event[0] & 0xFFFFFFFF != notify:
            continue
        if not event[7]:
            # Legacy X clients such as x11vnc may export only STRING.
            if target == utf8:
                target = string
                x.XConvertSelection(display, selection, target, selection, window, 0)
                continue
            sys.exit("no text")
        kind, fmt, size, rest, data = c.c_ulong(), c.c_int(), c.c_ulong(), c.c_ulong(), c.c_void_p()
        x.XGetWindowProperty(display, window, selection, 0, 262144, True, 0,
                             c.byref(kind), c.byref(fmt), c.byref(size), c.byref(rest), c.byref(data))
        if fmt.value != 8 or rest.value != 0:
            sys.exit("invalid property")
        text = c.string_at(data, size.value)
        if kind.value == string:
            text = text.decode("latin-1").encode()
        sys.stdout.buffer.write(text)
        break

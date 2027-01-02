#!/usr/bin/env python3
"""Draw the icons of the app's rows, cmd/q2-ytmusic/icons/<name>.jpg (menuicons.go says which row has which): a white line drawing on a dark square, for
light and dark themes alike (the firmware takes only JPEGs here, so nothing can be see-through).

    menu-icons.py        needs Pillow; run it only to change a drawing, the JPEGs are in git"""
import math, pathlib
from PIL import Image, ImageDraw

PX, UP = 64, 16  # the size the firmware draws, and how much larger it is drawn first
BACK, INK = (0x2c, 0x2c, 0x2e), (0xff, 0xff, 0xff)
W = 3.6  # a line's width
OUT = pathlib.Path(__file__).resolve().parent.parent/'cmd/q2-ytmusic/icons'


class Pen:
    def __init__(self):
        self.im = Image.new('RGB', (PX * UP, PX * UP), BACK)
        self.d = ImageDraw.Draw(self.im)

    def dot(self, x, y, r, c=INK):
        self.d.ellipse([(x - r) * UP, (y - r) * UP, (x + r) * UP, (y + r) * UP], fill=c)

    def line(self, *pts, w=W):
        for a, b in zip(pts, pts[1:]):
            self.d.line([a[0] * UP, a[1] * UP, b[0] * UP, b[1] * UP], fill=INK, width=round(w * UP))
        for x, y in pts:  # round ends and corners
            self.dot(x, y, w / 2)

    def ring(self, x, y, r, w=W):
        self.dot(x, y, r + w / 2)
        self.dot(x, y, r - w / 2, BACK)

    def arc(self, x, y, r, a, b, w=W):
        self.line(*[(x + r * math.cos(math.radians(t)), y + r * math.sin(math.radians(t)))
                    for t in range(a, b + 1, 3)], w=w)

    def fill(self, *pts, c=INK):
        self.d.polygon([(x * UP, y * UP) for x, y in pts], fill=c)


def shuffle(p):
    for s in (1, -1):
        y = lambda v: 32 + s * v
        p.line((15, y(-10)), (22, y(-10)), (38, y(10)), (48, y(10)))
        p.line((43, y(5)), (48, y(10)), (43, y(15)))


def search(p):
    p.ring(29, 29, 12)
    p.line((38, 38), (48, 48))


def home(p):
    p.line((14, 32), (32, 16), (50, 32))
    p.line((19, 29), (19, 48), (45, 48), (45, 29))
    p.line((32, 48), (32, 38))


def explore(p):
    p.ring(32, 32, 17)
    p.fill((41, 23), (35.5, 35.5), (23, 41), (28.5, 28.5))
    p.dot(32, 32, 2, BACK)


def note(p, x=0, y=0):
    p.line((25 + x, 43 + y), (25 + x, 19 + y), (45 + x, 15 + y), (45 + x, 39 + y))
    p.dot(20.5 + x, 43 + y, 6)
    p.dot(40.5 + x, 39 + y, 6)


def liked(p):
    pts = []
    for i in range(0, 361, 4):
        t = math.radians(i)
        pts.append((32 + 16 * math.sin(t) ** 3 * 1.08,
                    31 - 1.08 * (13 * math.cos(t) - 5 * math.cos(2 * t) - 2 * math.cos(3 * t) - math.cos(4 * t))))
    p.line(*pts)


def playlists(p):
    for y, x in ((19, 48), (29, 48), (39, 28)):
        p.line((15, y), (x, y))
    p.fill((37, 36), (51, 44), (37, 52))


def albums(p):
    p.ring(32, 32, 17)
    p.ring(32, 32, 5)


def artists(p):
    p.ring(32, 23, 8)
    p.arc(32, 50, 16, 180, 360)
    p.line((16, 50), (48, 50))


def subs(p):  # a bell, as YouTube's own
    p.line((17, 43), (47, 43), (43, 37), (43, 29))
    p.arc(32, 28, 11, 180, 360)
    p.line((21, 28), (21, 37), (17, 43))
    p.line((32, 14), (32, 17))
    p.arc(32, 47, 3, 0, 180)


def podcasts(p):
    p.d.rounded_rectangle([25 * UP, 13 * UP, 39 * UP, 37 * UP], 7 * UP, fill=INK)
    p.arc(32, 30, 13, 0, 180)
    p.line((32, 43), (32, 51))
    p.line((25, 51), (39, 51))


def downloads(p):
    p.line((32, 14), (32, 38))
    p.line((22, 29), (32, 39), (42, 29))
    p.line((16, 42), (16, 49), (48, 49), (48, 42))


def settings(p):  # sliders
    for y, x in ((20, 40), (32, 25), (44, 37)):
        p.line((15, y), (49, y))
        p.dot(x, y, 6.5, BACK)
        p.ring(x, y, 4)


def signin(p):  # an arrow into a door
    p.line((34, 15), (47, 15), (47, 49), (34, 49))
    p.line((15, 32), (36, 32))
    p.line((27, 23), (36, 32), (27, 41))


def signout(p):  # an arrow out of it
    p.line((30, 15), (17, 15), (17, 49), (30, 49))
    p.line((28, 32), (49, 32))
    p.line((40, 23), (49, 32), (40, 41))


def page(p):  # a page of shelves: a grid
    for x in (17, 35):
        for y in (17, 35):
            p.line((x, y), (x + 12, y), (x + 12, y + 12), (x, y + 12), (x, y))


def play(p):
    p.line((23, 16), (48, 32), (23, 48), (23, 16))


def pause(p):
    p.line((24, 17), (24, 47), w=6)
    p.line((40, 17), (40, 47), w=6)


def premium(p):  # a star
    p.line(*[(32 + r * math.sin(math.radians(a)), 33 - r * math.cos(math.radians(a)))
             for a, r in ((36 * i, (18, 8)[i % 2]) for i in range(11))])


def fmt(p):  # a wave of sound
    for x, h in ((15, 4), (23.5, 11), (32, 17), (40.5, 9), (49, 4)):
        p.line((x, 32 - h), (x, 32 + h))


def compat(p):  # a plug
    p.line((25, 14), (25, 24))
    p.line((39, 14), (39, 24))
    p.line((18, 25), (46, 25))
    p.line((21, 25), (21, 31))
    p.line((43, 25), (43, 31))
    p.arc(32, 31, 11, 0, 180)
    p.line((32, 42), (32, 51))


def lyrics(p):  # a speech bubble with lines
    p.line((15, 17), (49, 17), (49, 41), (32, 41), (23, 50), (23, 41), (15, 41), (15, 17))
    p.line((23, 25), (41, 25), w=3)
    p.line((23, 33), (35, 33), w=3)


def again(p):  # a circular arrow
    p.arc(32, 33, 16, 30, 327)
    p.line((47, 13), (47, 26), (34, 26))


def stop(p):  # a power button
    p.arc(32, 34, 16, -50, 230)
    p.line((32, 13), (32, 31))


def info(p):
    p.ring(32, 32, 17)
    p.dot(32, 24, 2.6)
    p.line((32, 31), (32, 41))


def cancel(p):
    p.line((19, 19), (45, 45))
    p.line((45, 19), (19, 45))


def clear(p):  # a bin
    p.line((16, 21), (48, 21))
    p.line((26, 20), (26, 15), (38, 15), (38, 20))
    p.line((20, 21), (22, 49), (42, 49), (44, 21))
    p.line((32, 28), (32, 42))


def done(p):
    p.ring(32, 32, 17)
    p.line((24, 33), (30, 39), (41, 26))


def add(p):
    p.line((32, 16), (32, 48))
    p.line((16, 32), (48, 32))


def addto(p):  # a playlist and a plus
    for y, x in ((19, 48), (29, 48), (39, 28)):
        p.line((15, y), (x, y))
    p.line((43, 36), (43, 52))
    p.line((35, 44), (51, 44))


def lib(p):  # a bookmark
    p.line((20, 15), (44, 15), (44, 49), (32, 39), (20, 49), (20, 15))


def prev(p):
    p.line((48, 32), (16, 32))
    p.line((28, 20), (16, 32), (28, 44))


def following(p):
    p.line((16, 32), (48, 32))
    p.line((36, 20), (48, 32), (36, 44))


ICONS = dict(signout=signout, page=page, play=play, pause=pause, premium=premium, fmt=fmt, compat=compat, lyrics=lyrics,
             reload=again, stop=stop, info=info, cancel=cancel, clear=clear, done=done, add=add, addto=addto,
             lib=lib, prev=prev, next=following,
             signin=signin, shuffle=shuffle, search=search, home=home, explore=explore, songs=note, liked=liked,
             playlists=playlists, albums=albums, artists=artists, subs=subs, podcasts=podcasts,
             downloads=downloads, settings=settings)

if __name__ == '__main__':
    OUT.mkdir(exist_ok=True)
    for name, draw in ICONS.items():
        p = Pen()
        draw(p)
        p.im.resize((PX, PX), Image.LANCZOS).save(OUT/f'{name}.jpg', quality=92, subsampling=0)

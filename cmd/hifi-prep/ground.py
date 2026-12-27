"""Invented depots, garrisons, works and truck stops beside real roads."""
import math
from frame import block_size, circle, frame, parkblock, rect, road

KINDS = ["depot", "truck stop", "garrison", "works"]


def make(site, kind, ang, rng):
    """v points away from the public road, which is at v = -170."""
    f = frame(0, 0, ang)
    big = {"depot": ("truck", 12, 3), "truck stop": ("truck", 14, 3), "garrison": ("van", 14, 4), "works": ("truck", 8, 2)}[kind]
    w, h = block_size(*big)
    fb = lambda u, v: f(u - w / 2, v - 90)
    gate = f(0, -165)
    site.gate = gate
    parkblock(site, fb, *big, [gate, f(0, -120)])
    for p in road([gate, f(0, -98)], 9):
        site.add("road", p)
    # Cars have their own small park next to it.
    cw, ch = block_size("car", 12, 2)
    fc = lambda u, v: f(u + w / 2 + 25, v - 90)
    parkblock(site, fc, "car", 12, 2, [gate, f(0, -125), f(w / 2 + 25 + cw / 2, -125)])
    for p in road([f(0, -125), f(w / 2 + 25 + cw / 2, -125), f(w / 2 + 25 + cw / 2, -98)], 7):
        site.add("road", p)
    top = -90 + h + 14
    W = max(190, w / 2 + 40 + cw)
    B = lambda u0, v0, u1, v1, k, hh: site.fits(rect(f, u0, v0, u1, v1)) and site.add(k, rect(f, u0, v0, u1, v1), hh, gap=4)
    if kind == "depot":
        for i in range(4):
            B(-W + 20 + i * 88, top, -W + 95 + i * 88, top + 42, "building", 11)
            B(-W + 20 + i * 88, top + 60, -W + 95 + i * 88, top + 84, "containers", 5.2 if i % 2 else 7.8)
    elif kind == "truck stop":
        B(-40, top, 30, top + 24, "building", 6)
        B(-W + 30, top, -W + 75, top + 20, "building", 5)
        for i in range(2):
            site.add("tank", circle(f, 60 + i * 20, top + 14, 6), 5)
    elif kind == "garrison":
        for i in range(5):
            for j in range(2):
                B(-W + 15 + i * 66, top + j * 38, -W + 65 + i * 66, top + 16 + j * 38, "building", 9)
        for i in range(4):
            B(-W + 15 + i * 58, top + 84, -W + 60 + i * 58, top + 112, "hangar", 9)
    else:
        B(-W + 20, top, -W + 160, top + 60, "building", 16)
        B(-W + 180, top, -W + 260, top + 45, "building", 12)
        for i in range(6):
            site.add("tank", circle(f, -W + 40 + i * 38, top + 90, 14), 14)
    edge = top + 125
    if kind != "truck stop":
        for a, b in (((-W, -140), (-12, -140)), ((12, -140), (W, -140)), ((W, -140), (W, edge)), ((-W, edge), (W, edge)), ((-W, -140), (-W, edge))):
            site.add("wall", rect(f, a[0] - .3, a[1] - .3, b[0] + .3, b[1] + .3), 2.6, use=False)
    for _ in range(60):
        u, v = rng.uniform(-W - 60, W + 60), rng.uniform(-150, edge + 60)
        p = circle(f, u, v, rng.uniform(4, 11), 9)
        if site.fits(p):
            site.add("trees", p, float(rng.uniform(4, 9)), gap=3)
    site.radius = math.hypot(W + 75, max(170, edge + 72))
    site.extra["use"] = kind

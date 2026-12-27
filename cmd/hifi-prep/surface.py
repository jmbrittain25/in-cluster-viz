"""Packs heights and water for internal/hifi/world. Sites level the ground first."""
import gzip
import numpy as np
from scipy import ndimage

W, S = 21.5, 29.5


def clean_water(m):
    """Fills lakes and ponds under about 2 km2: they hold no traffic and cost space."""
    lab, n = ndimage.label(m)
    size = np.bincount(lab.ravel())
    keep = size > 300
    keep[0] = False
    m = keep[lab]
    # The same for specks of land under about 6 cells, most of them ships and buoys.
    lab, n = ndimage.label(~m)
    size = np.bincount(lab.ravel())
    small = size < 6
    small[0] = False
    return (m | small[lab]).astype(np.uint8)


def pack(h, m, out):
    # Open water is flat: only cells of land and those next to them have a height.
    near = ndimage.binary_dilation(np.pad(m, ((0, 1), (0, 1)), mode="edge")[::10, ::10] == 0, iterations=2)
    write(np.round(np.where(near, dry(h), 0)).astype(np.int32), m, out)


def dry(h):
    """Land is above the sea but for the Jordan valley and the depressions of Egypt:
    elsewhere a height below zero is sea floor that leaked in at the coast."""
    lon, lat = np.meshgrid(W + np.arange(h.shape[1]) / 120, S + np.arange(h.shape[0]) / 120)
    deep = ((lon > 35.2) & (lon < 35.8) & (lat < 33.2)) | ((lat < 30.8) & (lon < 30.2))
    return np.where(deep, np.maximum(h, -435), np.maximum(h, 0))


def write(q, m, out):
    d = q.copy()
    d[1:] -= q[:-1]
    d2 = d.copy()
    d2[:, 1:] -= d[:, :-1]
    d2 = d2.astype(np.int16)
    # Low and high bytes apart pack better.
    raw = (d2.view(np.uint16) & 255).astype(np.uint8).tobytes() + (d2.view(np.uint16) >> 8).astype(np.uint8).tobytes()
    a = gzip.compress(raw, 9, mtime=0)
    open(f"{out}/height.bin.gz", "wb").write(a)
    b = np.packbits(m, axis=1, bitorder="little")
    x = b.copy()
    x[1:] ^= b[:-1]
    c = gzip.compress(x.tobytes(), 9, mtime=0)
    open(f"{out}/water.bin.gz", "wb").write(c)
    print("height", len(a), "water", len(c))


def lakes(h, m):
    """Cells of 1/20 degree that hold inland water, with its level in metres."""
    lab, n = ndimage.label(m)
    sea = lab[5400, 10200]  # open sea at 30 E, 34 N
    out = []
    for i, box in enumerate(ndimage.find_objects(lab), 1):
        if i == sea:
            continue
        r, c = np.nonzero(lab[box] == i)
        r, c = r + box[0].start, c + box[1].start
        level = float(np.percentile(h[r // 10, c // 10], 20))
        lat = S + r.mean() / 1200
        if abs(level) < 3 or level < 0 and not (c.mean() / 1200 + W > 35.2 and 30.9 < lat < 33.2):
            continue
        for k in np.unique(r // 60 * 320 + c // 60):
            out.append([int(k), round(level)])
    return out

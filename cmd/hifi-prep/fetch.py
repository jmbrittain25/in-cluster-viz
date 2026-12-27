"""Downloads what hifi-prep needs into a work folder: python3 fetch.py <folder>.

Sources and licences:
  heights    AWS Terrain Tiles (Mapzen/Tilezen: SRTM, GMTED, ETOPO1 and others), see
             https://github.com/tilezen/joerd/blob/master/docs/attribution.md
  water      ESA WorldCover 10 m 2021 v200, CC BY 4.0, (c) ESA WorldCover project,
             contains modified Copernicus Sentinel data (2021)
  runways    OurAirports, public domain
  roads, towns   Natural Earth 10m, public domain
"""
import concurrent.futures as cf, io, os, sys, urllib.request
import numpy as np, rasterio
from PIL import Image

os.environ.setdefault("CURL_CA_BUNDLE", os.environ.get("SSL_CERT_FILE", os.path.expanduser("~/.ccr/ca-bundle.crt")))
os.environ["GDAL_DISABLE_READDIR_ON_OPEN"] = "EMPTY_DIR"
out = sys.argv[1]
W, E, S, N = 21.5, 37.5, 29.5, 41.5  # the region and half a degree around it


def get(url):
    return urllib.request.urlopen(url, timeout=60).read()


def heights(z=8):
    n = 256 * 2**z
    X = lambda lon: (lon / 360 + 0.5) * n
    Y = lambda lat: (0.5 - np.arcsinh(np.tan(np.radians(lat))) / (2 * np.pi)) * n
    x0, x1, y0, y1 = int(X(W)) // 256, int(X(E)) // 256, int(Y(N)) // 256, int(Y(S)) // 256
    big = np.zeros(((y1 - y0 + 1) * 256, (x1 - x0 + 1) * 256), np.float32)

    def one(t):
        a = np.asarray(Image.open(io.BytesIO(get(f"https://elevation-tiles-prod.s3.amazonaws.com/terrarium/{z}/{t[0]}/{t[1]}.png"))).convert("RGB"), float)
        big[(t[1] - y0) * 256:(t[1] - y0 + 1) * 256, (t[0] - x0) * 256:(t[0] - x0 + 1) * 256] = a[..., 0] * 256 + a[..., 1] + a[..., 2] / 256 - 32768

    with cf.ThreadPoolExecutor(16) as ex:
        list(ex.map(one, [(x, y) for x in range(x0, x1 + 1) for y in range(y0, y1 + 1)]))
    from scipy.ndimage import map_coordinates
    lon, lat = np.meshgrid(np.linspace(W, E, 16 * 120 + 1), np.linspace(S, N, 12 * 120 + 1))
    h = map_coordinates(big, [Y(lat) - y0 * 256 - 0.5, X(lon) - x0 * 256 - 0.5], order=1, mode="nearest")
    np.save(f"{out}/height.npy", h.astype(np.float32))


def water():
    """1/1200 degree cells, row 0 in the south: 1 is water."""
    m = np.ones((14400, 19200), np.uint8)

    def one(t):
        la, lo = t
        url = f"/vsicurl/https://esa-worldcover.s3.eu-central-1.amazonaws.com/v200/2021/map/ESA_WorldCover_10m_2021_v200_N{la:02d}E{lo:03d}_Map.tif"
        try:
            with rasterio.open(url) as d:
                a = d.read(1, out_shape=(3600, 3600), resampling=rasterio.enums.Resampling.mode)
        except rasterio.errors.RasterioIOError as e:
            return f"{t} {e}"[:120]
        a = ((a == 80) | (a == 0))[::-1]
        r, c = round((la - S) * 1200), round((lo - W) * 1200)
        r0, c0, r1, c1 = max(r, 0), max(c, 0), min(r + 3600, 14400), min(c + 3600, 19200)
        m[r0:r1, c0:c1] = a[r0 - r:r1 - r, c0 - c:c1 - c]
        return f"{t} ok"

    with cf.ThreadPoolExecutor(8) as ex:
        for s in ex.map(one, [(la, lo) for la in range(27, 42, 3) for lo in range(21, 38, 3)]):
            print(s)
    np.save(f"{out}/water.npy", m)


def tables():
    raw = "https://raw.githubusercontent.com"
    for f, u in {"runways.csv": raw + "/davidmegginson/ourairports-data/main/runways.csv", "airports.csv": raw + "/davidmegginson/ourairports-data/main/airports.csv",
                 "roads.geojson": raw + "/nvkelso/natural-earth-vector/master/geojson/ne_10m_roads.geojson",
                 "towns.geojson": raw + "/nvkelso/natural-earth-vector/master/geojson/ne_10m_populated_places_simple.geojson"}.items():
        open(f"{out}/{f}", "wb").write(get(u))


if __name__ == "__main__":
    os.makedirs(out, exist_ok=True)
    tables(); heights(); water()

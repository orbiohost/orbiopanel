"""WCAG 2.2 contrast check for the design tokens in packages/ui/src/styles/globals.css.

Converts every OKLCH token to 8-bit sRGB (as the browser renders it) and fails if any
text/background pair, or text on a translucent tint of its own colour (badges, hover
states), is below 4.5:1 in either theme. Run by `make lint`; axe checks real pages in e2e.
"""
import math, re, sys
from pathlib import Path

path = sys.argv[1] if len(sys.argv) > 1 else str(Path(__file__).resolve().parents[2] / "packages/ui/src/styles/globals.css")
css = open(path, encoding="utf-8").read()
light_block = css[css.index("@theme inline"):css.index(".dark {")]
dark_block = css[css.index(".dark {"):css.index("@layer base")]

def tokens(block):
    out = {}
    for name, l, c, h in re.findall(r"--([a-z0-9-]+):\s*oklch\(([\d.]+) ([\d.]+) ([\d.]+)\)", block):
        out[name] = (float(l), float(c), float(h))
    return out

def oklch_to_srgb(l, c, h):
    a, b = c * math.cos(math.radians(h)), c * math.sin(math.radians(h))
    l_ = l + 0.3963377774 * a + 0.2158037573 * b
    m_ = l - 0.1055613458 * a - 0.0638541728 * b
    s_ = l - 0.0894841775 * a - 1.2914855480 * b
    L, M, S = l_ ** 3, m_ ** 3, s_ ** 3
    r = 4.0767416621 * L - 3.3077115913 * M + 0.2309699292 * S
    g = -1.2684380046 * L + 2.6097574011 * M - 0.3413193965 * S
    bl = -0.0041960863 * L - 0.7034186147 * M + 1.7076147010 * S
    return [min(1, max(0, x)) for x in (r, g, bl)]  # linear, clipped to gamut

def lum(lin):
    # quantise through 8-bit sRGB as the browser does
    def enc(x): return 12.92 * x if x <= 0.0031308 else 1.055 * x ** (1 / 2.4) - 0.055
    def dec(v): return v / 12.92 if v <= 0.04045 else ((v + 0.055) / 1.055) ** 2.4
    q = [round(enc(x) * 255) / 255 for x in lin]
    r, g, b = (dec(v) for v in q)
    return 0.2126 * r + 0.7152 * g + 0.0722 * b

def ratio(t, fg, bg):
    a, b = lum(oklch_to_srgb(*t[fg])), lum(oklch_to_srgb(*t[bg]))
    hi, lo = max(a, b), min(a, b)
    return (hi + 0.05) / (lo + 0.05)

PAIRS = [
    ("foreground", "background"), ("foreground", "card"), ("muted-foreground", "background"),
    ("muted-foreground", "card"), ("muted-foreground", "muted"), ("primary-foreground", "primary"),
    ("primary", "background"), ("primary", "card"), ("secondary-foreground", "secondary"),
    ("accent-foreground", "accent"), ("popover-foreground", "popover"), ("muted-foreground", "popover"),
    ("destructive", "background"), ("destructive", "card"), ("success", "background"), ("success", "card"),
    ("warning", "background"), ("warning", "card"), ("info", "background"), ("info", "card"),
    ("sidebar-foreground", "sidebar"), ("sidebar-accent-foreground", "sidebar-accent"),
    ("sidebar-primary-foreground", "sidebar-primary"),
]

light = tokens(light_block)
dark = {**light, **tokens(dark_block)}
fail = False
for label, t in (("light", light), ("dark", dark)):
    for fg, bg in PAIRS:
        r = ratio(t, fg, bg)
        flag = "" if r >= 4.5 else "   <-- below 4.5"
        fail |= r < 4.5
        print(f"{label:5} {fg:28} on {bg:16} {r:5.2f}:1{flag}")

# Text on a translucent tint of its own colour, e.g. text-destructive on bg-destructive/10 over the card.
# Alphas are the strongest each theme uses, hover states included (button.tsx, badge.tsx, *.tsx bg-*/15).
def enc8(lin):
    def enc(x): return 12.92 * x if x <= 0.0031308 else 1.055 * x ** (1 / 2.4) - 0.055
    return [enc(x) for x in lin]
def lum_srgb(rgb):
    def dec(v): return v / 12.92 if v <= 0.04045 else ((v + 0.055) / 1.055) ** 2.4
    q = [round(v * 255) / 255 for v in rgb]
    r, g, b = (dec(v) for v in q)
    return 0.2126 * r + 0.7152 * g + 0.0722 * b
TINTS = [("destructive", 0.15, 0.25), ("success", 0.15, 0.15), ("warning", 0.15, 0.15), ("info", 0.15, 0.15), ("primary", 0.10, 0.10)]
for label, t in (("light", light), ("dark", dark)):
    for name, a_light, a_dark in TINTS:
        a = a_light if label == "light" else a_dark
        for base in ("card", "background"):
            fg = enc8(oklch_to_srgb(*t[name]))
            bg0 = enc8(oklch_to_srgb(*t[base]))
            bg = [a * f + (1 - a) * b for f, b in zip(fg, bg0)]
            l1, l2 = lum_srgb(fg), lum_srgb(bg)
            r = (max(l1, l2) + 0.05) / (min(l1, l2) + 0.05)
            flag = "" if r >= 4.5 else "   <-- below 4.5"
            fail |= r < 4.5
            print(f"{label:5} {name:28} on {name}/{int(a*100)} over {base:10} {r:5.2f}:1{flag}")
sys.exit(1 if fail else 0)

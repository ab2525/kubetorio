#!/usr/bin/env python3
"""Build the Kubetorio M1 visual-vocabulary quick-reference PDF.

Editable source for docs/visual-vocabulary/kubetorio-visual-quick-reference.pdf.
Run from anywhere:

    python3 docs/visual-vocabulary/build.py
    make visual-guide

Requires Python 3, Pillow 9.1+ and a scalable TrueType font (DejaVu Sans,
Liberation Sans or Arial; override with KUBETORIO_FONT / KUBETORIO_FONT_BOLD).
All source images live in this directory or docs/prototypes, so no Factorio
client, game server, network access, or absolute path is needed to regenerate
the guide.
"""

import os

from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

HERE = Path(__file__).resolve().parent
PROTOTYPES = HERE.parent / "prototypes"
ASSETS = HERE / "assets"
OUT = HERE / "kubetorio-visual-quick-reference.pdf"

# A4 landscape at 300 dpi. Text remains crisp when printed and when zoomed.
PAGE_W, PAGE_H = 3508, 2480
BG = (247, 244, 237)
PAPER = (255, 253, 248)
INK = (31, 41, 51)
MUTED = (78, 91, 103)
LINE = (207, 201, 189)
WHITE = (255, 255, 255)
AMBER = (196, 112, 0)
BLUE = (31, 99, 196)
RED = (190, 48, 48)
GREEN = (21, 126, 82)
TEAL = (0, 126, 137)
PURPLE = (112, 67, 166)
ORANGE = (183, 91, 20)

SANS_REGULAR = [
    os.environ.get("KUBETORIO_FONT"),
    "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf",
    "/usr/share/fonts/dejavu/DejaVuSans.ttf",
    "/System/Library/Fonts/Supplemental/Arial.ttf",
    "/Library/Fonts/Arial.ttf",
    "/usr/share/fonts/truetype/liberation2/LiberationSans-Regular.ttf",
    "/usr/share/fonts/truetype/liberation/LiberationSans-Regular.ttf",
    "/usr/share/fonts/truetype/freefont/FreeSans.ttf",
]
SANS_BOLD = [
    os.environ.get("KUBETORIO_FONT_BOLD"),
    "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf",
    "/usr/share/fonts/dejavu/DejaVuSans-Bold.ttf",
    "/System/Library/Fonts/Supplemental/Arial Bold.ttf",
    "/Library/Fonts/Arial Bold.ttf",
    "/usr/share/fonts/truetype/liberation2/LiberationSans-Bold.ttf",
    "/usr/share/fonts/truetype/liberation/LiberationSans-Bold.ttf",
    "/usr/share/fonts/truetype/freefont/FreeSansBold.ttf",
]
MONO_REGULAR = [
    "/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf",
    "/usr/share/fonts/dejavu/DejaVuSansMono.ttf",
    "/System/Library/Fonts/SFNSMono.ttf",
    "/System/Library/Fonts/Supplemental/Courier New.ttf",
]


def font(size, bold=False):
    paths = SANS_BOLD if bold else SANS_REGULAR
    for path in paths:
        if path and Path(path).is_file():
            return ImageFont.truetype(path, size=size)
    kind = "bold" if bold else "regular"
    raise RuntimeError(
        f"no scalable {kind} TrueType font found. Install DejaVu Sans, "
        "Liberation Sans or Arial, or set KUBETORIO_FONT / "
        "KUBETORIO_FONT_BOLD to a .ttf file."
    )


def mono(size):
    for path in MONO_REGULAR:
        if path and Path(path).is_file():
            return ImageFont.truetype(path, size=size)
    return font(size)


def wrap(draw, text, face, width):
    """Word-wrap one paragraph, preserving explicit line breaks."""
    lines = []
    for raw in text.split("\n"):
        if not raw:
            lines.append("")
            continue
        words = raw.split()
        current = words[0]
        for word in words[1:]:
            candidate = current + " " + word
            if draw.textlength(candidate, font=face) <= width:
                current = candidate
            else:
                lines.append(current)
                current = word
        lines.append(current)
    return lines


class Page:
    def __init__(self):
        self.image = Image.new("RGB", (PAGE_W, PAGE_H), BG)
        self.draw = ImageDraw.Draw(self.image)

    def text(
        self,
        x,
        y,
        text,
        size=40,
        color=INK,
        bold=False,
        width=None,
        line_gap=12,
        face=None,
    ):
        face = face or font(size, bold)
        lines = wrap(self.draw, text, face, width) if width else text.split("\n")
        line_height = size + line_gap
        for line in lines:
            self.draw.text((x, y), line, font=face, fill=color)
            y += line_height
        return y

    def header(self, kicker, title, subtitle, number):
        self.text(100, 58, kicker.upper(), size=30, color=MUTED, bold=True)
        self.text(100, 108, title, size=76, bold=True)
        self.text(100, 222, subtitle, size=38, color=MUTED)
        tag = f"KUB-141  ·  {number} / 5"
        face = font(30, True)
        tw = self.draw.textlength(tag, font=face)
        self.draw.rounded_rectangle(
            (PAGE_W - 100 - tw - 44, 62, PAGE_W - 100, 116), radius=22, fill=INK
        )
        self.draw.text((PAGE_W - 100 - tw - 22, 70), tag, font=face, fill=WHITE)
        self.draw.line((100, 306, PAGE_W - 100, 306), fill=LINE, width=3)

    def footer(self, number, note="M1 study aid; gate sign-off remains a human action"):
        self.draw.line((100, 2394, PAGE_W - 100, 2394), fill=LINE, width=3)
        self.text(100, 2410, note, size=28, color=MUTED)
        label = f"Kubetorio visual vocabulary  ·  {number}"
        face = font(28)
        tw = self.draw.textlength(label, font=face)
        self.draw.text((PAGE_W - 100 - tw, 2410), label, font=face, fill=MUTED)

    def panel(self, box, fill=PAPER, outline=LINE, radius=28, width=3):
        self.draw.rounded_rectangle(box, radius=radius, fill=fill, outline=outline, width=width)

    def marker(self, x, y, number, color, radius=34):
        self.draw.ellipse(
            (x - radius, y - radius, x + radius, y + radius),
            fill=color,
            outline=WHITE,
            width=5,
        )
        face = font(34, True)
        text = str(number)
        tw = self.draw.textlength(text, font=face)
        self.draw.text((x - tw / 2, y - 24), text, font=face, fill=WHITE)

    def label(self, x, y, text, color, size=34):
        face = font(size, True)
        tw = self.draw.textlength(text, font=face)
        box = (x, y, x + tw + 34, y + size + 26)
        self.draw.rounded_rectangle(box, radius=12, fill=color)
        self.draw.text((x + 17, y + 11), text, font=face, fill=WHITE)
        return box

    def image_fit(self, source, box, background=(25, 31, 37), outline=LINE):
        """Fit an image inside box; return the placed rectangle and scale."""
        x0, y0, x1, y1 = box
        self.draw.rounded_rectangle(box, radius=18, fill=background, outline=outline, width=3)
        scale = min((x1 - x0) / source.width, (y1 - y0) / source.height)
        size = (max(1, round(source.width * scale)), max(1, round(source.height * scale)))
        resized = source.resize(size, Image.Resampling.LANCZOS)
        placed = (
            round(x0 + (x1 - x0 - size[0]) / 2),
            round(y0 + (y1 - y0 - size[1]) / 2),
            0,
            0,
        )
        placed = (placed[0], placed[1], placed[0] + size[0], placed[1] + size[1])
        self.image.paste(resized, placed[:2])
        return placed, scale


def open_image(path):
    return Image.open(path).convert("RGB")


def crop(source, box):
    return source.crop(tuple(round(v) for v in box))


def draw_box(draw, box, color, width=7):
    draw.rectangle(box, outline=color, width=width)


def world_closeup(x, y):
    """World tile -> m1-smelting-close.png pixel (camera documented by KUB-43)."""
    return 1024 + (x + 108) * 28.8, 640 + (y + 48) * 28.8


def world_overview(x, y):
    """World tile -> m1-three-district-overview.png pixel."""
    return 1280 + (x + 28) * 8, 720 + (y + 36) * 8


def box_around(point, tiles, scale=28.8):
    x, y = point
    half = tiles * scale / 2
    return x - half, y - half, x + half, y + half


def clip_box(box, bounds):
    """Intersect a drawing rectangle with a card, or return None."""
    x0 = max(box[0], bounds[0])
    y0 = max(box[1], bounds[1])
    x1 = min(box[2], bounds[2])
    y1 = min(box[3], bounds[3])
    if x1 <= x0 or y1 <= y0:
        return None
    return x0, y0, x1, y1


def page_one():
    page = Page()
    page.header(
        "Kubetorio · M1 field guide",
        "Visual vocabulary in 60 seconds",
        "Three-District Factory · learn the shapes before the no-explanation demo",
        1,
    )
    source = open_image(ASSETS / "m1-three-district-overview.png")
    placed, scale = page.image_fit(source, (80, 350, 3428, 2230))
    ox, oy = placed[:2]

    def ov(x, y):
        px, py = world_overview(x, y)
        return ox + px * scale, oy + py * scale

    districts = [
        ("SMELTING", -144, -64, 72, 56, (196, 112, 0)),
        ("CIRCUITS", -64, -64, 72, 56, (31, 128, 190)),
        ("LOGISTICS", 16, -64, 72, 56, (44, 143, 75)),
    ]
    for name, x, y, w, h, color in districts:
        x0, y0 = ov(x, y)
        x1, y1 = ov(x + w, y + h)
        draw_box(page.draw, (x0, y0, x1, y1), color, width=9)
        page.label(x0 + 18, y0 + 18, f"DISTRICT · {name}", color, size=32)

    # One workload's header and pods, shown as a repeated group in Smelting.
    hx, hy = world_overview(-118, -54)
    hx, hy = ox + hx * scale, oy + hy * scale
    page.draw.rectangle(
        (hx - 58 * scale, hy - 58 * scale, hx + 58 * scale, hy + 58 * scale),
        outline=BLUE,
        width=8,
    )
    page.label(hx - 210 * scale, hy - 124 * scale, "WORKLOAD HEADER", BLUE, size=30)

    pod_centers = []
    for name, x in (("a", -130), ("b", -116), ("c", -102)):
        px, py = world_overview(x, -28)
        px, py = ox + px * scale, oy + py * scale
        pod_centers.append((px, py))
        page.draw.rectangle(
            (px - 48 * scale, py - 48 * scale, px + 48 * scale, py + 48 * scale),
            outline=RED,
            width=8,
        )
        page.draw.text((px - 12, py + 46 * scale), name, font=font(30, True), fill=WHITE)
    pb = pod_centers[1]
    page.label(pb[0] - 125 * scale, pb[1] + 95 * scale, "POD = ONE MACHINE", RED, size=30)

    band = (120, 2258, PAGE_W - 120, 2368)
    page.draw.rounded_rectangle(band, radius=22, fill=INK)
    page.text(
        160,
        2276,
        "READ THE NESTING  ·  district (namespace) → Node Yard + workload line + service + warehouse → repeated pod machines",
        size=38,
        color=WHITE,
        bold=True,
        width=PAGE_W - 320,
        line_gap=8,
    )
    page.footer(1)
    return page.image


def page_two():
    page = Page()
    page.header(
        "One district, decoded",
        "Smelting: every object has a job",
        "The coloured boxes are an annotated legend; the sidebar names the fixture objects",
        2,
    )
    source = open_image(ASSETS / "m1-smelting-close.png")
    placed, scale = page.image_fit(source, (80, 350, 2128, 1630), outline=(92, 88, 80))
    ox, oy = placed[:2]

    def cp(x, y):
        px, py = world_closeup(x, y)
        return ox + px * scale, oy + py * scale

    def world_box(x, y, tiles):
        x0, y0, x1, y1 = box_around(world_closeup(x, y), tiles)
        return ox + x0 * scale, oy + y0 * scale, ox + x1 * scale, oy + y1 * scale

    # 1: district hazard border along the visible north edge.
    x0, y0 = cp(-144, -64)
    x1, y1 = cp(-72, -62)
    draw_box(page.draw, (x0, y0, x1, y1), AMBER, width=9)
    page.marker(x0 + 44, y0 + 42, 1, AMBER)

    boxes = [
        (2, -134, -52, 6.0, PURPLE),
        (3, -118, -54, 4.2, BLUE),
        (4, -106, -54, 5.0, GREEN),
    ]
    for number, x, y, tiles, color in boxes:
        box = world_box(x, y, tiles)
        draw_box(page.draw, box, color)
        page.marker(box[0] + 10, box[1] + 10, number, color, radius=30)

    # 5: endpoint inserters; 6: repeated pods. Mark every member, not just one.
    for idx, x in enumerate((-130, -116, -102)):
        ibox = world_box(x, -31, 2.0)
        draw_box(page.draw, ibox, TEAL, width=6)
        if idx == 0:
            page.marker(ibox[0] - 2, ibox[1] - 2, 5, TEAL, radius=28)
        pbox = world_box(x, -28, 4.0)
        draw_box(page.draw, pbox, RED, width=7)
        page.draw.text(
            (pbox[0] + 8, pbox[3] - 48),
            ("a", "b", "c")[idx],
            font=font(34, True),
            fill=WHITE,
        )
        if idx == 0:
            page.marker(pbox[0] - 4, pbox[1] - 4, 6, RED, radius=30)

    # 7: warehouse strip.
    for x, y, tiles in ((-88, -56, 3.0), (-83, -56, 3.0), (-88, -46, 4.0)):
        box = world_box(x, y, tiles)
        draw_box(page.draw, box, ORANGE, width=7)
    config_box = world_box(-88, -56, 3.0)
    page.marker(config_box[0] - 2, config_box[1] - 2, 7, ORANGE, radius=30)

    panel = (2200, 350, 3428, 1630)
    page.panel(panel)
    entries = [
        (1, "District / hazard border", "Striped edge + Smelting nameplate. It encloses the whole namespace.", AMBER),
        (2, "Node Yard / node", "5×5 refinery-like kt-node, Node/worker-01. One building per node.", PURPLE),
        (3, "Workload header", "Deployment/smelter. One header starts the line; header + all member pods = workload.", BLUE),
        (4, "Service hub", "Service/smelter. Green service lines fan out toward the pod row.", GREEN),
        (5, "Endpoint inserters", "Small arms at the pod positions: the endpoint cue between service and machine.", TEAL),
        (6, "Pods", "Three repeated kt-pod machines: smelter-a, smelter-b, smelter-c. One machine = one pod.", RED),
        (7, "Warehouse strip", "Wooden chest = ConfigMap; steel chest = Secret; tank = PVC. Orange line = mount.", ORANGE),
    ]
    y = 386
    for number, title, body, color in entries:
        page.marker(2252, y + 24, number, color, radius=27)
        page.text(2302, y, title, size=36, color=color, bold=True, width=1078, line_gap=7)
        y = page.text(2302, y + 47, body, size=32, color=INK, width=1078, line_gap=8) + 20
    page.text(2252, y + 2, "STATUS DATA · not a world overlay in M1", size=29, color=PURPLE, bold=True, width=1120, line_gap=7)
    y = page.text(
        2252,
        y + 45,
        "ready = running; pending = smelter-c. Catalog icons: green check / clock.",
        size=30,
        color=INK,
        width=1120,
        line_gap=8,
    )
    if y > 1610:
        raise RuntimeError(f"page 2 sidebar overflow: y={y}")

    page.panel((80, 1690, 3428, 2348))
    page.text(120, 1724, "Relationship lines and the belt cue", size=46, bold=True)
    columns = [
        (120, 810, BLUE, "Network / blue", "Workload header → each member pod. This is the workload grouping cue."),
        (970, 810, GREEN, "Service / green", "Service hub → endpoints and pods. Follow it as the feed route."),
        (1820, 770, ORANGE, "Storage / orange", "PVC tank → the pod that mounts it."),
        (2630, 758, TEAL, "Feed belt / kt-belt", "The catalog has the physical belt. This M1 fixture draws routes as lines: hub → feed → inserter → pod."),
    ]
    for x, width, color, title, body in columns:
        page.draw.rounded_rectangle((x, 1808, x + 18, 2276), radius=8, fill=color)
        page.text(x + 42, 1808, title, size=34, color=color, bold=True, width=width - 42, line_gap=8)
        page.text(x + 42, 1860, body, size=32, color=INK, width=width - 42, line_gap=9)
    page.footer(2)
    return page.image


def page_three():
    page = Page()
    page.header(
        "Do not confuse these three",
        "Border ≠ workload ≠ pod",
        "Same Smelting pixels, three different scopes; learn the silhouette before the names",
        3,
    )
    source = open_image(ASSETS / "m1-smelting-close.png")
    cards = [
        (80, 1080, AMBER, "1 · DISTRICT EDGE", "BOUNDARY", (560, 90, 1500, 430)),
        (1204, 1080, BLUE, "2 · WORKLOAD HEADER", "LINE START", (500, 270, 960, 740)),
        (2328, 1100, RED, "3 · POD + ENDPOINT", "ONE MACHINE", (585, 1010, 1000, 1280)),
    ]
    bodies = [
        "The long yellow-black edge and nameplate wrap the whole namespace. It is a boundary, not a workload and not a machine.",
        "One header building starts the line. The workload is this header plus every repeated member pod — not the header alone.",
        "One repeated assembling machine is one pod. The small arm above it is an endpoint inserter, not another pod.",
    ]
    footers = [
        "Scope: the whole namespace",
        "Scope: one workload and all its members",
        "Scope: exactly one pod",
    ]
    for (x, width, color, title, chip, crop_box), body, footer in zip(cards, bodies, footers):
        page.panel((x, 350, x + width, 2090), outline=color, width=5)
        page.text(x + 42, 392, title, size=44, color=color, bold=True, width=width - 84, line_gap=8)
        clipped = crop(source, crop_box)
        box = (x + 42, 540, x + width - 42, 1390)
        page.image_fit(clipped, box)
        # Map source pixels into the fitted crop so annotations stay exact.
        scale = min((box[2] - box[0]) / clipped.width, (box[3] - box[1]) / clipped.height)
        px = box[0] + ((box[2] - box[0]) - clipped.width * scale) / 2
        py = box[1] + ((box[3] - box[1]) - clipped.height * scale) / 2

        def local(wx, wy):
            sx, sy = world_closeup(wx, wy)
            return px + (sx - crop_box[0]) * scale, py + (sy - crop_box[1]) * scale

        if color == AMBER:
            a = local(-144, -64)
            b = local(-72, -62)
            visible = clip_box((a[0], a[1], b[0], b[1]), box)
            if visible:
                draw_box(page.draw, visible, AMBER, width=10)
        elif color == BLUE:
            cx, cy = local(-118, -54)
            side = 4.2 * 28.8 * scale
            draw_box(page.draw, (cx - side / 2, cy - side / 2, cx + side / 2, cy + side / 2), BLUE, width=10)
            page.marker(cx, cy - side / 2 - 48 * scale, "H", BLUE, radius=38)
        else:
            cx, cy = local(-116, -28)
            side = 4.0 * 28.8 * scale
            draw_box(page.draw, (cx - side / 2, cy - side / 2, cx + side / 2, cy + side / 2), RED, width=10)
            ix, iy = local(-116, -31)
            i_side = 2.0 * 28.8 * scale
            draw_box(page.draw, (ix - i_side / 2, iy - i_side / 2, ix + i_side / 2, iy + i_side / 2), TEAL, width=9)
            page.label(cx - 150 * scale, cy + side / 2 + 24 * scale, "POD", RED, size=42)
            page.label(ix - 150 * scale, iy - i_side / 2 - 100 * scale, "INSERTER", TEAL, size=36)
        page.text(x + 42, 1434, chip, size=30, color=color, bold=True)
        y = page.text(x + 42, 1486, body, size=38, width=width - 84, line_gap=13)
        page.text(x + 42, max(y + 34, 1938), footer, size=34, color=color, bold=True, width=width - 84, line_gap=9)

    page.draw.rounded_rectangle((80, 2140, 3428, 2348), radius=24, fill=INK)
    page.text(
        130,
        2174,
        "POINT TEST  ·  Encloses the plot? District. Starts the line? Workload header. One of the repeated machines? Pod.",
        size=42,
        color=WHITE,
        bold=True,
        width=3268,
        line_gap=12,
    )
    page.text(
        130,
        2270,
        "The large 5×5 building at the far left of Smelting is the node — bigger and more complex than a pod.",
        size=34,
        color=(224, 229, 234),
        width=3268,
        line_gap=8,
    )
    page.footer(3)
    return page.image


def page_four():
    page = Page()
    page.header(
        "Prototype-catalog cues",
        "Node, feed, warehouse and badge",
        "Existing KUB-36 catalog assets, read with the KUB-43 fixture labels",
        4,
    )
    cards = [
        (80, 350, 1734, 1260, PROTOTYPES / "node.png", PURPLE, "NODE YARD / NODE",
         "5×5 refinery silhouette: one Kubernetes node. The fixture labels it Node/worker-01. Larger and more complex than any pod."),
        (1774, 350, 3428, 1260, PROTOTYPES / "workload.png", GREEN, "FEED BELT + ENDPOINT INSERTERS",
         "Catalog kt-belt is the physical feed belt. In the fixture, follow the green service route from the hub to the pod row; the small inserter is the endpoint cue at a pod."),
        (80, 1300, 1734, 2210, PROTOTYPES / "logistics.png", ORANGE, "CHEST + TANK CUES",
         "Wooden chest = ConfigMap. Steel chest = Secret. Storage tank = PersistentVolumeClaim. The orange storage line ties a tank to its mounting pod."),
        (1774, 1300, 3428, 2210, PROTOTYPES / "badges.png", PURPLE, "BADGE MEANING (REFERENCE)",
         "Catalog icons: green check = ready / running; clock = pending. smelter-c carries pending in fixture data. M1 stores badge IDs; status overlays are later work."),
    ]
    for x0, y0, x1, y1, path, color, title, body in cards:
        page.panel((x0, y0, x1, y1), outline=color, width=4)
        source = open_image(path)
        page.image_fit(source, (x0 + 34, y0 + 100, x0 + 760, y1 - 46))
        page.text(x0 + 802, y0 + 110, title, size=40, color=color, bold=True, width=x1 - x0 - 844, line_gap=9)
        page.text(x0 + 802, y0 + 214, body, size=36, width=x1 - x0 - 844, line_gap=13)
        page.text(
            x0 + 802,
            y1 - 174,
            "Prototype: " + path.name,
            size=28,
            color=MUTED,
            width=x1 - x0 - 844,
            line_gap=8,
        )
    page.draw.rounded_rectangle((80, 2244, 3428, 2350), radius=18, fill=(236, 229, 215))
    page.text(
        120,
        2264,
        "Fixture badge data: ready + pending. The full M3 status/badge vocabulary belongs to KUB-60.",
        size=36,
        color=INK,
        bold=True,
        width=3268,
        line_gap=8,
    )
    page.footer(4)
    return page.image


def page_five():
    page = Page()
    page.header(
        "Learning-material evidence",
        "Closed-book self-check + KUB-43 retest",
        "Use this after pages 1–4; the answer key is for the learner, not a gate verdict",
        5,
    )
    page.panel((80, 350, 2130, 2348))
    page.panel((2190, 350, 3428, 2348))
    x, width = 132, 1946
    y = 394
    page.text(x, y, "1 · Study, then close the guide", size=44, bold=True, width=width)
    y = page.text(
        x,
        y + 66,
        "Open only the original KUB-43 evidence: m1-three-district-overview.png and m1-smelting-close.png. Do not read their captions or pages 1–4 while answering.",
        size=37,
        width=width,
        line_gap=11,
    ) + 32
    page.text(x, y, "2 · Point and answer without help", size=44, bold=True, width=width)
    y += 70
    questions = [
        ("A", "Which large outlined area is a district? What is its name?"),
        ("B", "Which group is a workload? Name its header and all of its member pods."),
        ("C", "Which single machine is one pod? Which nearby part is only an endpoint cue?"),
    ]
    for letter, question in questions:
        page.marker(x + 28, y + 28, letter, INK, radius=29)
        y = page.text(x + 82, y, question, size=37, width=width - 82, line_gap=10) + 22
    y += 12
    page.text(x, y, "3 · Check the answers", size=44, bold=True, width=width)
    y += 68
    answers = [
        ("A", "Any hazard-bordered tinted plot: Smelting, Circuits or Logistics.", AMBER),
        ("B", "Smelting: Deployment/smelter header + smelter-a, smelter-b and smelter-c.", BLUE),
        ("C", "One of those three assembling machines, e.g. smelter-b; the small arm above it is the inserter.", RED),
    ]
    for letter, answer, color in answers:
        page.marker(x + 28, y + 28, letter, color, radius=29)
        y = page.text(x + 82, y, answer, size=37, width=width - 82, line_gap=10) + 22
    page.draw.rounded_rectangle((x, 2130, 2078, 2294), radius=20, fill=(226, 237, 224))
    page.text(
        x + 30,
        2154,
        "STUDY-AID PASS  ·  A, B and C all correct without hints. If any answer was a guess, revisit page 3 and retry with the other two districts.",
        size=35,
        color=(34, 91, 50),
        bold=True,
        width=1918 - 30,
        line_gap=10,
    )

    x, width = 2242, 1134
    y = 394
    page.text(x, y, "What this records", size=44, color=BLUE, bold=True, width=width)
    y = page.text(
        x,
        y + 66,
        "The material, its expected answers and its regeneration path are ready for a later KUB-43 second-person retest. This does not assert that a new person has already passed, and it does not sign off the M1 gate.",
        size=35,
        width=width,
        line_gap=10,
    ) + 28
    page.text(x, y, "Coverage", size=38, bold=True, width=width)
    y = page.text(
        x,
        y + 56,
        "District + hazard border; Node Yard; workload header + repeated members; service hub; endpoint inserters; belt/feed-line cue; ConfigMap and Secret chests; PVC tank; ready and pending badges.",
        size=34,
        width=width,
        line_gap=9,
    ) + 30
    page.text(x, y, "Retest handoff", size=38, bold=True, width=width)
    y += 56
    steps = [
        "1. Pick someone who did not implement the fixture; disclose any prior exposure.",
        "2. Show the six KUB-43 images in M1-demo-runbook.md order, with no explanation.",
        "3. Ask Part A verbatim; record the person's own answers and any hints separately.",
        "4. Write the result in Main/KUB-43/M1-second-person-signoff.md.",
        "5. A human reviewer decides pass/fail and the gate verdict.",
    ]
    for step in steps:
        y = page.text(x, y, step, size=33, width=width, line_gap=8) + 14
    y += 12
    page.text(x, y, "Regenerate", size=38, bold=True, width=width)
    y += 58
    page.draw.rounded_rectangle((x, y, 3376, y + 158), radius=14, fill=INK)
    page.text(x + 24, y + 20, "make visual-guide", size=32, color=WHITE, face=mono(32))
    page.text(x + 24, y + 72, "python3 docs/visual-vocabulary/build.py", size=28, color=(220, 227, 233), face=mono(28))
    page.text(x, y + 182, "Requires Python 3 + Pillow. Sources and README are beside the PDF.", size=30, color=MUTED, width=width, line_gap=8)
    if y + 240 > 2320:
        raise RuntimeError(f"page 5 right panel overflow: y={y}")
    page.footer(5, "KUB-141 · learning aid only · M1 gate sign-off remains a human action")
    return page.image


def main():
    required = [
        ASSETS / "m1-three-district-overview.png",
        ASSETS / "m1-smelting-close.png",
        PROTOTYPES / "node.png",
        PROTOTYPES / "workload.png",
        PROTOTYPES / "logistics.png",
        PROTOTYPES / "badges.png",
    ]
    missing = [str(path) for path in required if not path.is_file()]
    if missing:
        raise SystemExit("missing source images:\n  " + "\n  ".join(missing))

    pages = [page_one(), page_two(), page_three(), page_four(), page_five()]
    pages[0].save(
        OUT,
        "PDF",
        save_all=True,
        append_images=pages[1:],
        resolution=300.0,
        quality=94,
        title="Kubetorio visual vocabulary — M1 quick reference",
        author="Kubetorio project (KUB-141)",
        subject="District, workload, pod and fixture cues for the three-district M1 demo",
    )
    print(f"wrote {OUT} ({OUT.stat().st_size / 1024 / 1024:.1f} MiB, {len(pages)} pages)")


if __name__ == "__main__":
    main()
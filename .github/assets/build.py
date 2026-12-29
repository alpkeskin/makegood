# /// script
# requires-python = ">=3.10"
# dependencies = ["uharfbuzz>=0.45"]
# ///
"""Draws the logo and the README diagrams. Run: uv run .github/assets/build.py

In building work, making good is repairing the gap you left. So a brick is a
recorded step, a dashed gap is a step whose outcome is unknown, and yellow is the
repair. Text becomes outlines, because GitHub shows images without web fonts.
"""

import pathlib
import tempfile
import urllib.request

import uharfbuzz as hb

OUT = pathlib.Path(__file__).parent
FONTS = {  # both under the SIL Open Font License
    "sans": "https://github.com/google/fonts/raw/main/ofl/archivo/Archivo%5Bwdth,wght%5D.ttf",
    "mono": "https://github.com/google/fonts/raw/main/ofl/martianmono/MartianMono%5Bwdth,wght%5D.ttf",
}
STYLES = {
    "brand": ("sans", {"wght": 800, "wdth": 112}),
    "bold": ("sans", {"wght": 700, "wdth": 104}),
    "text": ("sans", {"wght": 500, "wdth": 100}),
    "mono": ("mono", {"wght": 500, "wdth": 87}),
}
THEMES = {
    "light": {"ink": "#16181d", "paper": "#ffffff", "muted": "#565d6b", "line": "#b9bfca"},
    "dark": {"ink": "#e8ebf0", "paper": "#0d1117", "muted": "#9aa4b2", "line": "#4a5260"},
}
YELLOW, ON_YELLOW = "#ffc61a", "#16181d"


def load_fonts():
    cache = pathlib.Path(tempfile.gettempdir()) / "makegood-fonts"
    cache.mkdir(exist_ok=True)
    fonts = {}
    for style, (family, axes) in STYLES.items():
        file = cache / f"{family}.ttf"
        if not file.exists():
            urllib.request.urlretrieve(FONTS[family], file)
        font = hb.Font(hb.Face(hb.Blob.from_file_path(str(file))))
        font.set_variations(axes)
        fonts[style] = font
    return fonts


class Canvas:
    def __init__(self, fonts, theme, width, height, label, css=""):
        self.fonts, self.width, self.height, self.label, self.css = fonts, width, height, label, css
        self.c = THEMES[theme]
        self.body, self.glyphs = [], {}

    def add(self, svg):
        self.body.append(svg)

    def measure(self, s, size, style):
        return self._shape(s, style)[1] * size / self.fonts[style].face.upem

    def _shape(self, s, style):
        buf = hb.Buffer()
        buf.add_str(s)
        buf.guess_segment_properties()
        hb.shape(self.fonts[style], buf)
        return list(zip(buf.glyph_infos, buf.glyph_positions)), sum(p.x_advance for p in buf.glyph_positions)

    def text(self, x, y, s, size, style="text", fill=None, anchor="start", cls=""):
        font = self.fonts[style]
        scale = size / font.face.upem
        shaped, total = self._shape(s, style)
        x -= {"start": 0, "middle": total * scale / 2, "end": total * scale}[anchor]
        uses, pen = [], 0
        for info, pos in shaped:
            key = f"{style[0]}{info.codepoint}"
            if key not in self.glyphs:
                self.glyphs[key] = outline(font, info.codepoint)
            if self.glyphs[key]:
                uses.append(f'<use href="#{key}" x="{pen + pos.x_offset}"/>')
            pen += pos.x_advance
        self.add(f'<g class="{cls}" fill="{fill or self.c["ink"]}" transform="translate({x:.1f} {y:.1f}) scale({scale:.5f} {-scale:.5f})">{"".join(uses)}</g>')

    def brick(self, x, y, w, h, kind="solid", cls=""):
        c = self.c
        look = {
            "solid": f'fill="{c["ink"]}"',
            "open": f'fill="{c["paper"]}" stroke="{c["ink"]}" stroke-width="2.5"',
            "gap": f'fill="none" stroke="{c["muted"]}" stroke-width="2.5" stroke-dasharray="9 7"',
            "refused": f'fill="none" stroke="{c["line"]}" stroke-width="2.5"',
            "good": f'fill="{YELLOW}"' + (f' stroke="{ON_YELLOW}" stroke-width="2.5"' if c["ink"] == ON_YELLOW else ""),
        }[kind]
        self.add(f'<rect class="{cls}" x="{x}" y="{y}" width="{w}" height="{h}" rx="3" {look}/>')

    def on(self, kind):
        return {"solid": self.c["paper"], "open": self.c["ink"], "gap": self.c["muted"], "refused": self.c["muted"], "good": ON_YELLOW}[kind]

    def labelled(self, x, y, w, h, kind, title, note="", style="bold", size=23, cls=""):
        self.brick(x, y, w, h, kind, cls)
        if note:
            self.text(x + 20, y + h / 2 - 5, title, size, style, self.on(kind), cls=cls)
            self.text(x + 20, y + h / 2 + 24, note, 19, "text", self.on(kind), cls=cls)
        else:
            self.text(x + 20, y + h / 2 + size * 0.35, title, size, style, self.on(kind), cls=cls)

    def line(self, d, color="ink", width=2.5, cls="", dash=""):
        dash = f' stroke-dasharray="{dash}"' if dash else ""
        self.add(f'<path class="{cls}" d="{d}" fill="none" stroke="{self.c[color]}" stroke-width="{width}"{dash}/>')

    def arrow(self, x1, x2, y, color="ink", cls=""):
        s = 9 if x2 > x1 else -9
        self.line(f"M{x1} {y}H{x2}M{x2 - s} {y - 7}L{x2} {y}L{x2 - s} {y + 7}", color, cls=cls)

    def mark(self, x, y, s):
        """Four courses of brick with the missing one put back. 10 by 10 units."""
        for bx, by, bw, kind in [(0, 0, 6, 0), (6.5, 0, 3.5, 0), (0, 2.6, 3, 0), (3.5, 2.6, 6.5, 1),
                                 (0, 5.2, 6, 0), (6.5, 5.2, 3.5, 0), (0, 7.8, 3, 0), (3.5, 7.8, 6.5, 0)]:
            fill = YELLOW if kind else self.c["ink"]
            self.add(f'<rect x="{x + bx * s:.2f}" y="{y + by * s:.2f}" width="{bw * s:.2f}" height="{2.1 * s:.2f}" fill="{fill}"/>')

    def save(self, name):
        defs = "".join(f'<path id="{k}" d="{d}"/>' for k, d in sorted(self.glyphs.items()) if d)
        style = f"<style>{self.css}</style>" if self.css else ""
        body = "".join(self.body).replace(' class=""', "")
        (OUT / name).write_text(
            f'<svg xmlns="http://www.w3.org/2000/svg" width="{self.width}" height="{self.height}" viewBox="-2 -2 {self.width + 4} {self.height + 4}" '
            f'role="img" aria-label="{self.label}">{style}<defs>{defs}</defs>{body}</svg>\n')


def outline(font, gid):
    d = []
    funcs = hb.DrawFuncs()
    funcs.set_move_to_func(lambda x, y, _: d.append(f"M{x:.0f} {y:.0f}"))
    funcs.set_line_to_func(lambda x, y, _: d.append(f"L{x:.0f} {y:.0f}"))
    funcs.set_quadratic_to_func(lambda a, b, x, y, _: d.append(f"Q{a:.0f} {b:.0f} {x:.0f} {y:.0f}"))
    funcs.set_cubic_to_func(lambda a, b, e, f, x, y, _: d.append(f"C{a:.0f} {b:.0f} {e:.0f} {f:.0f} {x:.0f} {y:.0f}"))
    funcs.set_close_path_func(lambda _: d.append("Z"))
    font.draw_glyph(gid, funcs, None)
    return "".join(d)


def logo(fonts, theme):
    c = Canvas(fonts, theme, 0, 92, "makegood")
    c.mark(0, 2, 8.8)
    c.text(108, 69, "makegood", 70, "brand")
    c.width = round(108 + c.measure("makegood", 70, "brand"))
    c.save(f"logo-{theme}.svg")


def hero(fonts, theme):
    # The story plays once and stops on the finished picture.
    css = (".gone,.ask,.good{animation:show .35s both}.gone{animation:lost 2.2s both}"
           ".ask{animation-delay:2.4s}.good{animation-delay:3.2s}"
           "@keyframes show{from{opacity:0}}@keyframes lost{0%,25%{opacity:0}35%,90%{opacity:1}to{opacity:0}}"
           ".gone{opacity:0}@media(prefers-reduced-motion:reduce){*{animation:none!important}}")
    c = Canvas(fonts, theme, 1200, 426, "Agents change other systems through makegood. A new server whose reply was lost is "
               "looked up, found, and not created twice.", css)
    top, h, step = 104, 84, 92
    c.text(0, 40, "Your agent", 25, "bold")
    c.text(0, 70, "asks for an action", 20, "text", c.c["muted"])
    c.text(392, 40, "makegood", 25, "bold")
    c.text(392, 70, "writes it down, makes the call, settles the result", 20, "text", c.c["muted"])
    c.text(1200, 40, "Your APIs", 25, "bold", anchor="end")
    c.text(1200, 70, "where it really happens", 20, "text", c.c["muted"], anchor="end")

    for i, name in enumerate(["LangGraph", "OpenAI Agents SDK", "Any MCP client", "Any HTTP client"]):
        y = top + i * 69
        c.brick(0, y, 236, 61, "open")
        c.text(18, y + 38, name, 21, "text")
        c.line(f"M236 {y + 30.5}H300", "ink")
    c.line(f"M300 {top + 29.2}V{top + 3 * 69 + 31.8}", "ink")
    c.arrow(300, 376, top + 134)

    rows = [("crm.update", "done", "CRM"), ("server.create", "", "Cloud"), ("email.send", "done", "Email")]
    for i, (name, note, api) in enumerate(rows):
        y, x = top + i * step, 392 if i % 2 == 0 else 416
        w = 438 if i % 2 == 0 else 414
        c.brick(x, y, w, h, "solid")
        c.text(x + 22, y + 51, name, 23, "mono", c.c["paper"])
        if note:
            c.text(x + w - 22, y + 50, note, 21, "text", c.c["paper"], "end")
        c.brick(1030, y, 170, h, "open")
        c.text(1050, y + 50, api, 23, "bold")
        c.arrow(842, 1018, y + 26)
        if i != 1:
            c.arrow(1018, 842, y + 58)
    y = top + step
    # The new server: its reply is cut, and the gap is filled.
    c.line(f"M1018 {y + 58}H984M876 {y + 58}H842M851 {y + 51}L842 {y + 58}L851 {y + 65}", "ink")
    c.brick(884, y + 40, 92, 36, "gap")
    c.text(930, y + 65, "lost", 20, "text", c.c["muted"], "middle", "gone")
    c.brick(884, y + 40, 92, 36, "good", "ask")
    c.text(930, y + 65, "found", 20, "bold", ON_YELLOW, "middle", "ask")
    c.text(808, y + 50, "reply lost", 21, "text", c.c["paper"], "end", "gone")
    c.brick(674, y + 22, 138, 40, "good", "good")
    c.text(743, y + 49, "made good", 21, "bold", ON_YELLOW, "middle", "good")
    c.text(392, 418, "The reply got lost, so makegood looked for the server instead of creating a second one.", 21, "text", c.c["muted"])
    c.save(f"hero-{theme}.svg")


def retry(fonts, theme):
    c = Canvas(fonts, theme, 1200, 402, "With a plain retry, a lost reply leads to two refunds. makegood records the refund, "
               "looks it up after the lost reply, and ends with one.")
    lanes = [
        ("Plain retry, for example of a refund", 44, [("solid", "Send refund", "it works", 196), ("gap", "Reply lost", "did it work?", 196),
                             ("solid", "Send again", "it works again", 408)], "2", "refunds", "open"),
        ("The same refund with makegood", 236, [("solid", "Write down", "before the call", 196), ("solid", "Send refund", "it works", 196),
                           ("gap", "Reply lost", "did it work?", 196), ("good", "Look it up", "it did", 204)], "1", "refund", "good"),
    ]
    for title, y, steps, count, unit, end in lanes:
        c.text(0, y, title, 25, "bold")
        x = 0
        for kind, head, note, w in steps:
            c.labelled(x, y + 22, w, 92, kind, head, note)
            x += w + 8
        c.arrow(x + 8, x + 84, y + 68)
        c.text(x + 110, y + 103, count, 104, "brand")
        c.text(x + 122 + c.measure(count, 104, "brand"), y + 103, unit, 27, "bold")
    c.line("M0 182H1200", "line", 1.5)
    c.text(0, 394, "With an idempotency key, makegood sends the same request again instead. With neither, a person decides.", 21, "text", c.c["muted"])
    c.save(f"retry-{theme}.svg")


def endings(fonts, theme):
    c = Canvas(fonts, theme, 1200, 430, "A transaction ends in one of three ways: completed, undone in reverse order, "
               "or handed to a person when nobody can tell what happened.")
    rows = [
        ("Everything worked", "COMPLETED", "all steps stay",
         [("solid", "account.create", "done"), ("solid", "license.assign", "done"), ("solid", "email.send", "done")]),
        ("A step failed", "COMPENSATED", "undone, last one first",
         [("open", "account.create", "closed second"), ("open", "license.assign", "released first"), ("refused", "email.send", "refused")]),
        ("Nobody can tell", "REQUIRES_ATTENTION", "a person decides",
         [("solid", "account.create", "done"), ("solid", "license.assign", "done"), ("gap", "email.send", "no reply, no way to check")]),
    ]
    for i, (why, state, what, steps) in enumerate(rows):
        y = 8 + i * 146
        c.text(0, y + 24, why, 25, "bold")
        x = 0
        for (kind, name, note), w in zip(steps, (232, 232, 300)):
            c.brick(x, y + 40, w, 82, kind)
            c.text(x + 18, y + 75, name, 20, "mono", c.on(kind))
            c.text(x + 18, y + 105, note, 20, "text", c.on(kind))
            x += w + 8
        c.arrow(x + 8, x + 60, y + 81)
        c.text(x + 80, y + 77, state, 22, "mono")
        if i == 2:  # the person is who makes it good
            c.brick(x + 80, y + 87, c.measure(what, 21, "bold") + 28, 35, "good")
            c.text(x + 94, y + 112, what, 21, "bold", ON_YELLOW)
        else:
            c.text(x + 80, y + 107, what, 21, "text", c.c["muted"])
    c.save(f"endings-{theme}.svg")


def demo(fonts, theme):
    """The output of a real run, from demo.txt. Lines appear in turn, slower than they really do."""
    lines = (OUT / "demo.txt").read_text().rstrip("\n").split("\n")
    css = ".l{animation:show .2s both}@keyframes show{from{opacity:0}}@media(prefers-reduced-motion:reduce){*{animation:none!important}}"
    step = 26
    c = Canvas(fonts, theme, 1200, 0, "Output of makegood demo. A refund is made, makegood is killed before the reply, comes back, looks for the "
               "refund and finds it. With makegood one refund was made, with a plain retry two.", css)
    c.text(0, 20, "makegood demo", 21, "mono")
    y = 58
    for i, line in enumerate(lines):
        c.css += f".l{i}{{animation-delay:{(i + 1) * 4.5 / len(lines):.2f}s}}"
        if not line.strip():
            y += step * 0.6
            continue
        size, x = 18, (len(line) - len(line.lstrip())) * 11
        s = line.strip()
        found, count = s.endswith("found"), s.startswith("Refunds made")
        if found or (count and s.endswith("makegood: 1")):  # yellow is the repair, as in the other drawings
            c.brick(x - 8, y - 18, round(c.measure(s, size, "mono")) + 16, 25, "good", f"l l{i}")
            c.text(x, y, s, size, "mono", ON_YELLOW, cls=f"l l{i}")
        else:
            strong = count or not line.startswith(" ") and s.startswith("With")
            c.text(x, y, s, size, "mono", c.c["ink"] if strong else c.c["muted"], cls=f"l l{i}")
        y += step
    c.height = round(y - step + 8)
    c.save(f"demo-{theme}.svg")


def social(fonts):
    """The card that shows up where the repository is shared. GitHub wants a PNG, made from this with Chrome:
    chrome --headless --screenshot=social.png --window-size=1280,640 social.svg"""
    c = Canvas(fonts, "dark", 1280, 640, "makegood. Your AI agent will fail halfway. makegood won't leave it there.")
    c.add(f'<rect x="-9" y="-9" width="1298" height="658" fill="{c.c["paper"]}"/>')
    for row in range(6):
        for col in range(3):
            x, y = 896 + row % 2 * 108 + col * 216, 4 + row * 107
            if (row, col) == (3, 0):
                c.brick(x, y, 206, 97, "good")
            else:
                c.add(f'<rect x="{x}" y="{y}" width="206" height="97" rx="3" fill="#252c38"/>')
    c.mark(80, 80, 6.4)
    c.text(160, 129, "makegood", 52, "brand")
    for i, line in enumerate(["Your AI agent", "will fail halfway.", "makegood won't", "leave it there."]):
        c.text(76, 236 + i * 82, line, 78, "brand", YELLOW if i > 1 else None)
    c.text(80, 548, "The reliability layer for actions", 30, "text", c.c["muted"])
    c.text(80, 588, "AI agents take in other systems", 30, "text", c.c["muted"])
    c.save("social.svg")


if __name__ == "__main__":
    loaded = load_fonts()
    for t in THEMES:
        for draw in (logo, hero, retry, endings, demo):
            draw(loaded, t)
    social(loaded)

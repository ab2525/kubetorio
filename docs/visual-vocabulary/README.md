# Kubetorio visual quick-reference

[Open the PDF](kubetorio-visual-quick-reference.pdf) — a five-page M1 study aid
for the three-district fixture. It is deliberately narrower than the full
spec: a learner should be able to point to a district, a workload and a pod,
then recognise the Node Yard, service hub, endpoint inserters, feed route,
warehouse objects and the fixture's `ready` / `pending` badge data.

This is KUB-141 learning material for a later KUB-43 retest. **It is not an M1
gate sign-off and it does not record a human recognition pass.** Page 5 has
the closed-book questions, expected answers and the handoff to
`M1-second-person-signoff.md`.

## Regenerate

From the repository root:

```sh
make visual-guide
```

Equivalent direct command:

```sh
python3 docs/visual-vocabulary/build.py
```

The only tool requirement is Python 3 with Pillow 9.1 or newer and a scalable
TrueType font. DejaVu Sans, Liberation Sans and Arial are found automatically
on common macOS and Linux layouts. If none is available, the generator stops
with an error rather than producing a tiny-text PDF. Set `KUBETORIO_FONT` and
`KUBETORIO_FONT_BOLD` to explicit `.ttf` paths when using another font.

```sh
python3 -m pip install Pillow
```

`build.py` is the editable source: page copy, layout, colours, callout
positions and the output PDF are all defined there. No Factorio client,
server, Docker image, network access or machine-specific path is needed.
The script writes `kubetorio-visual-quick-reference.pdf` beside itself and
prints its size and page count. It refuses to fall back to Pillow's
fixed-size bitmap font, so a missing scalable font is a visible error, not an
unreadable artifact.

## Source images and annotation geometry

The two fixture screenshots in `assets/` are byte-for-byte copies of the
KUB-43 evidence in project Files (`Main/KUB-43/`), not recaptures:

| Repository file | Source evidence | SHA-256 |
|---|---|---|
| `assets/m1-three-district-overview.png` | `Main/KUB-43/m1-three-district-overview.png` | `e56232e48e618923bf3bee85fcd721db2c37c24e01fcf8701f125b83062005a4` |
| `assets/m1-smelting-close.png` | `Main/KUB-43/m1-smelting-close.png` | `4a2af5e91121afa38a0fd6279d6a150500de8fd6af2021e9851cb98c8eb2af58` |

The close-up callouts are computed from `test/fixtures/three-district.yaml`
and the documented KUB-43 camera (`zoom=0.9`, centre `(-108,-48)`, 2048×1280),
not placed by eye. The overview uses its documented `zoom=0.25`, centre
`(-28,-36)`, 2560×1440. Change the fixture or recapture geometry and the
corresponding transforms in `build.py` must be updated together.

The remaining panels are the existing KUB-36 prototype-catalog assets:
`../prototypes/node.png`, `workload.png`, `logistics.png` and `badges.png`.
They are inputs only; the generator never modifies them.

## Scope notes

- The M1 fixture has no `kt-belt` entities. Its service, network and storage
  relationships are coloured render lines. The guide therefore teaches the
  route as hub → feed → inserter → pod, and identifies `kt-belt` as the
  catalog's physical belt prototype.
- The M1 mod stores badge IDs but does not draw world badge overlays. The
  guide gives the catalog meanings (`ready` = green check, `pending` = clock)
  and says which fixture pod carries `pending`; it does not pretend a clock
  icon is visible in the screenshot. Full M3 status/badge vocabulary remains
  with KUB-60.
- Page 5's self-check is evidence that the material is ready for a retest.
  Only a second person and the human gate reviewer can complete the KUB-43
  recognition and gate decisions.
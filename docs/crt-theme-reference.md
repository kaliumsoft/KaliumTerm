# CRT theme reference (cool-retro-term)

Reference for the **CRT Green** and **CRT Amber** terminal themes, taken from
[swordfish90/cool-retro-term](https://github.com/swordfish90/cool-retro-term).

## Effect parameters (default profile)

Source: `app/qml/ApplicationSettings.qml` in cool-retro-term. Values are 0 to 1
unless noted. cool-retro-term does not publish separate Green and Amber presets
in that file, so these are its default profile values.

| Parameter        | Value | Meaning                                  |
|------------------|-------|------------------------------------------|
| staticNoise      | 0.12  | Animated noise over the screen           |
| screenCurvature  | 0.3   | Barrel distortion of the glass           |
| glowingLine      | 0.2   | Bright noise lines, a sync-glitch look   |
| burnIn           | 0.25  | Ghosting of previous frames              |
| bloom            | 0.55  | Glow around bright glyphs                |
| jitter           | 0.2   | Horizontal jitter of glyphs              |
| horizontalSync   | 0.08  | Rolling horizontal sync band             |
| flickering       | 0.1   | Brightness flicker over time             |
| rgbShift         | 0.0   | Chroma shift (off)                       |
| chromaColor      | 0.25  | Color bleed                              |
| saturationColor  | 0.25  | Saturation of the phosphor color         |
| contrast         | 0.80  |                                          |
| brightness       | 0.5   |                                          |
| _frameShininess  | 0.2   | Glass highlight on the frame             |
| _frameSize       | 0.2   | Frame thickness                          |
| _screenRadius    | 0.2   | Rounded corner radius                    |

## What KaliumTerm does

KaliumTerm paints the themes as a MyGo shader pass (`crtGlass` in
`native/style.go`), with a plain-painter fallback when the GPU is not available.

| Effect           | KaliumTerm                         | Status              |
|------------------|----------------------------------|---------------------|
| Bloom            | Halo sampled from the backdrop   | Done                |
| Scanlines        | Cosine scan per pixel row        | Done                |
| Vignette/glass   | Edge darkening                   | Done                |
| Sweep band       | Moving bright band               | Done                |
| Static noise     | Per-frame hash noise             | Added (see code)    |
| Flicker          | Time-based brightness            | Added (see code)    |
| Curvature        | Not done                         | Would warp glyph hit-testing |
| Jitter, burn-in  | Not done                         | Needs frame history |
| RGB shift        | Not done                         | Off in reference    |

Curvature is left out on purpose. The shader samples the backdrop only, so
warping it would move the glyphs without moving the mouse coordinates.

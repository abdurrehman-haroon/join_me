# Starry Night: sign-in intro and night map

Handoff spec for the night theme added 2026-11-30. The sign-in screen opens on a moving
sky painted after Van Gogh's "The Starry Night" (1889, public domain) above the 3D Lahore
tour; Explore's map uses the same night skin. The create flow's place picker keeps the
day skin.

Code: `frontend/src/StarryNightSky.tsx` (sky shader, `night` palette), `SignInScreen.tsx`,
`WelcomeScene.tsx`, `exploreMap.ts` (`loadSkinnedMapStyle(url, signal, "night" | "day")`),
`ExploreScreen.tsx` (night overlays). Libraries: `@shopify/react-native-skia` 2.6 (shader),
`react-native-reanimated` 4.5 (clock on the UI thread). Both need a native build.

## Layers (back to front)

| Layer | What | Motion layer |
|---|---|---|
| Night | `night.deep` screen background, shown while the map loads | — |
| City | MapLibre 3D tour, night skin, gold route and star stops | secondary |
| Sky | Skia canvas, top 62% of the screen, fades out over its lower 45% | ambient |
| Shade | Gradient to `night.deep` behind the card (50% → 80% of height) | — |
| Brand | "join me." + tagline, top 92 pt, left 24 pt; star behind the dot | primary |
| Lanterns | Two floating cards (welcome step only) | secondary |
| Card | Welcome / sign-up / sign-in / code / reset forms | primary |

## Tokens (`night` in StarryNightSky.tsx)

| Token | Value | Use |
|---|---|---|
| `deep` | `#0A1433` | Screen, darkest sky, card shade |
| `navy` | `#12224F` | Card and lantern background |
| `cobalt` | `#1E3A7B` | Back button, filled code box |
| `line` | `#2C4A86` | Card edge (decorative) |
| `field` | `#0D1A40` | Text field and code box fill |
| `fieldLine` | `#5573B3` | Text field, code box and back button borders |
| `cream` | `#F6EFD9` | Main text, logo |
| `muted` | `#AFC0DA` | Secondary text |
| `placeholder` | `#8597BC` | Placeholders |
| `star` | `#F4D35E` | Primary button, links, kickers, focus, route, stars |
| `moon` | `#F2A541` | Moon (shader) |
| `ink` | `#0A1433` | Text on `star` |
| `error` | `#FF9B8A` | Error messages |

Type is unchanged: Barlow Condensed (display), DM Sans (body), sizes as before.

Night map skin (`exploreMap.ts` `skins.night`): ground `#0E1B3D`, water `#123B5E`, green
`#14304A`, building footprints `#1C2D5E`, 3D buildings `#22346A`→`#3A5592` by height with
one in six lit `#C9A24A` (by feature ID; none lit if a tile has no IDs), roads `#24386B`,
motorway/trunk/primary `#B8964A`, casings `#16244C`, labels `#E3DAB8` on `#0E1B3D`.
Explore overlays: district outline `#F4D35E` (fill 10%), place outline `#E3DAB8` (60%),
top/bottom shade `#0A1433` at 40%, sports grounds unchanged.

## The sky shader

Domain-warped noise turned by two vortices (the great swirl at 42%/40% and a smaller
counter-swirl at 80%/34%), drawn as thin brushstroke bands with bristle grain in
`deep → ultramarine → cobalt → pale → cream`. Seven Van Gogh stars (core, glow,
rippling rings) and a crescent moon top right. Uniforms: `resolution`, `time`, `reveal`
(0–1), `touch` (pt), `touchAmount` (0–1), `tilt` (−1–1 per axis).

The brand area (left 60–95% of width, 60–230 pt from the top) is shaded 62% towards
`deep` so the cream tagline keeps ≥ 4.5:1 over the brightest stroke.

## Motion

Personality: calm and elegant (gas/fluid materials: slow, no overshoot). Primary motion
is the brand and card; the sky is ambient at ≤ 15% amplitude.

| Element | Trigger | Animation | Duration | Easing |
|---|---|---|---|---|
| Sky | Screen opens | Fades in from night (`reveal` 0→1) | 1600 ms | ease-out cubic |
| Stars | During reveal | Ignite one by one, 7 × ~96 ms apart (≤ 600 ms) | 480 ms each | smoothstep |
| Moon | During reveal | Rises 3% and brightens | with reveal | — |
| Brand | Screen opens | Rises 40 pt and fades in, after 300 ms | 1100 ms | ease-out expo |
| Dot star | After brand lands (1000 ms) | Scales 0.3→1 and fades in | 600 ms | ease-out cubic |
| Dot star | Then, looping | Breathes, opacity 0.75–1, scale 0.96–1.04 | 3 s each way | sine in-out |
| Card | Screen opens | Rises 80 pt and fades in (unchanged) | 1100 ms | ease-out expo |
| Swirls | Continuous | Turn ±0.35 rad on 60–70 s cycles; paint drifts | — | sine |
| Stars | Continuous | Twinkle ±15%, out of step | ~7 s | sine |
| Sky | Form opens / closes | Slows to a stop / restarts | 700 ms | sine in-out |
| Sky | Finger down / moves on the city | A swirl forms under the finger | 160 ms | ease-out quad |
| Sky | Finger lifts | Swirl settles | 1200 ms | ease-out cubic |
| Sky | Phone tilt | Shifts 1.2% (paint) and 2% (stars) | per sensor update | — |
| Lanterns | Phone tilt / idle | Parallax and bob (unchanged) | 2.6 s bob | sine |

Reduce Motion: the sky is painted still at a fixed moment with every star lit; no clock,
reveal, touch or tilt. Brand and dot star appear without movement; the camera jumps.

## States

| Element | State | Behaviour |
|---|---|---|
| Primary button | Default / pressed / disabled / busy | `star` with `ink` label / 0.85 opacity, 0.985 scale / 0.45 opacity / `ink` spinner |
| Text field | Default / focused | `fieldLine` border / `star` border; dark keyboard |
| Code box | Empty / active / filled | `fieldLine` / `star` 2 pt / `cobalt` fill, `muted` border |
| Google button | All | White, Google's own styling (brand rules) |
| Apple button | All | White style on the dark card (Apple HIG) |
| Error | Any form | `error` text under the form, server's message |
| Map | Loading or failed | Night background and sky stay; the city never blocks the card |

## Edge cases

- Small phones: the sky is 62% of screen height; brand and lanterns keep their fixed
  positions; the card scrolls when the keyboard leaves too little room.
- Lit buildings depend on tile feature IDs; without them the city is all blue.
- The brand shade is fixed to the brand's layout (top 92 pt). Move both together.
- The sky keeps drawing while the welcome step is open; it stops when a form opens and
  when the screen unmounts on sign-in.

## Copy

Reviewed with the UX copy skill: the existing copy stays ("Drop a pin. Find company.",
"Never go alone.", lantern cards). It is specific and action-led; themed rewrites added
mood but lost meaning.

## Accessibility (WCAG 2.1 AA, 2026-11-30)

| Pair | Ratio | Needs |
|---|---|---|
| cream on navy (titles, body, labels) | 13.4 | 4.5 |
| muted on navy | 8.3 | 4.5 |
| star on navy (kicker, link) | 10.5 | 4.5 |
| ink on star (primary button) | 12.3 | 4.5 |
| error on navy | 7.5 | 4.5 |
| placeholder on field | 5.8 | 4.5 |
| cream on cobalt (code digit, back arrow) | 9.4 | 4.5 |
| fieldLine vs navy / field (borders) | 3.3 / 3.6 | 3.0 |
| star focus border vs navy | 10.5 | 3.0 |
| tagline over brightest stroke, with brand shade | ≥ 5.0 | 4.5 |
| map labels | 12.1 | 4.5 |

- The sky and dot star are hidden from screen readers; the logo reads as one heading,
  "join me".
- Moving content: the sky and camera move continuously behind the welcome step
  (WCAG 2.2.2). They stop when a form opens and honour Reduce Motion; there is no
  separate pause control yet.
- Touch targets: back button 36 pt plus 12 pt hit slop; show/hide password 10 pt slop.

## Tracking and freshness

No activities: the screen is signed out and answers no product question beyond the
existing sign-in outcomes. No data to keep fresh: the tour stops are built in.

import { Canvas, Fill, Shader, Skia } from "@shopify/react-native-skia";
import { useEffect, useMemo } from "react";
import { StyleSheet, useWindowDimensions } from "react-native";
import {
  Easing,
  useDerivedValue,
  useFrameCallback,
  useSharedValue,
  withTiming,
  type SharedValue,
} from "react-native-reanimated";

// The sign-in screen's sky, painted after Van Gogh's "The Starry Night" (1889, public
// domain): brushstroke swirls in ultramarine and cobalt, ringed yellow stars and a
// crescent moon. It covers the top of the screen and fades into the night map below.
// One GPU shader draws it; Reanimated advances its clock on the UI thread, so the
// JavaScript thread stays free for the map camera. See design/starry-night/README.md.


// Uniform order and names must match the shader below. If the shader cannot compile,
// the sky is left out and the screen keeps its plain night background.
const sky = makeSky(`
uniform float2 resolution;
uniform float time;
uniform float reveal;
uniform float2 touch;
uniform float touchAmount;
uniform float2 tilt;

float hash(float2 p) {
  p = fract(p * float2(123.34, 456.21));
  p += dot(p, p + 45.32);
  return fract(p.x * p.y);
}

float noise(float2 p) {
  float2 i = floor(p);
  float2 f = fract(p);
  float2 u = f * f * (3.0 - 2.0 * f);
  return mix(mix(hash(i), hash(i + float2(1.0, 0.0)), u.x),
             mix(hash(i + float2(0.0, 1.0)), hash(i + float2(1.0, 1.0)), u.x), u.y);
}

float fbm(float2 p) {
  float value = 0.0;
  float amplitude = 0.5;
  for (int octave = 0; octave < 4; octave++) {
    value += amplitude * noise(p);
    p = p * 2.03 + float2(1.7, 9.2);
    amplitude *= 0.5;
  }
  return value;
}

// Turns the plane around centre, most at the centre and fading out by radius.
float2 swirl(float2 p, float2 centre, float radius, float strength) {
  float2 d = p - centre;
  float angle = strength * exp(-dot(d, d) / (radius * radius));
  float s = sin(angle);
  float c = cos(angle);
  return centre + float2(c * d.x - s * d.y, s * d.x + c * d.y);
}

// A Van Gogh star: a hot core, a soft glow and rings that ripple outwards. Each star
// ignites in turn during the reveal, then twinkles by up to 15%, out of step.
float star(float2 p, float2 centre, float size, float phase, float order) {
  float d = length(p - centre);
  float ignite = smoothstep(order * 0.06, order * 0.06 + 0.3, reveal);
  float twinkle = 1.0 + 0.15 * sin(time * 0.9 + phase);
  float core = 1.0 - smoothstep(0.0, size * 0.4, d);
  float glow = exp(-d / (size * 1.1)) * 0.55;
  float rings = (0.5 + 0.5 * sin(d / size * 4.0 - time * 0.7 + phase)) * exp(-d / (size * 1.4)) * 0.22;
  return (core + glow + rings) * twinkle * ignite;
}

half4 main(float2 fragCoord) {
  float2 uv = fragCoord / resolution;
  float aspect = resolution.x / resolution.y;
  // Stars sit in front of the swirls, so they drift a little further with the tilt.
  float2 starSpace = float2(uv.x * aspect, uv.y) + tilt * 0.02;
  float2 p = float2(uv.x * aspect, uv.y) + tilt * 0.012;

  // The great swirl and its smaller companion breathe on 60–70 s cycles; a finger
  // stirs its own small swirl that settles when it lifts.
  p = swirl(p, float2(0.42 * aspect, 0.40), 0.30, 3.4 + 0.35 * sin(time * 0.09));
  p = swirl(p, float2(0.80 * aspect, 0.34), 0.15, -2.6 + 0.25 * sin(time * 0.11 + 1.3));
  float2 finger = float2(touch.x / resolution.x * aspect, touch.y / resolution.y);
  p = swirl(p, finger, 0.16, 2.4 * touchAmount);

  // Wind: the paint drifts slowly through a warped noise field.
  float2 q = float2(fbm(p * 2.0 + float2(0.0, time * 0.025)), fbm(p * 2.0 + float2(5.2, -time * 0.02)));
  float n = fbm(p * 2.6 + q * 1.6);
  // Brushstrokes: thin bands that follow the flow, with bristle grain across them.
  float strokes = smoothstep(0.15, 0.85, 0.5 + 0.5 * sin(n * 16.0 + q.y * 4.0));
  float grain = noise(p * float2(90.0, 30.0) + q * 8.0);
  // Short dabs rather than unbroken lines, as if laid down with a loaded brush.
  float dabs = smoothstep(0.3, 0.7, noise(q * 18.0 + n * 30.0));
  strokes *= mix(0.5, 1.0, dabs);

  half3 deep = half3(0.039, 0.078, 0.200);
  half3 ultramarine = half3(0.098, 0.200, 0.470);
  half3 cobalt = half3(0.180, 0.360, 0.640);
  half3 pale = half3(0.560, 0.700, 0.800);
  half3 cream = half3(0.930, 0.890, 0.640);
  half3 teal = half3(0.300, 0.550, 0.620);
  half3 colour = mix(deep, ultramarine, smoothstep(0.0, 0.95, uv.y + n * 0.35));
  colour = mix(colour, teal, smoothstep(0.42, 0.62, n) * (1.0 - strokes) * 0.35);
  colour = mix(colour, cobalt, smoothstep(0.36, 0.6, n) * strokes * 0.9);
  colour = mix(colour, pale, smoothstep(0.48, 0.68, n) * strokes * 0.8);
  colour = mix(colour, cream, smoothstep(0.6, 0.78, n) * strokes * 0.55);
  colour *= 0.94 + 0.12 * grain;

  float stars = 0.0;
  stars += star(starSpace, float2(0.12 * aspect, 0.10), 0.022, 0.0, 0.0);
  stars += star(starSpace, float2(0.30 * aspect, 0.20), 0.016, 1.7, 2.0);
  stars += star(starSpace, float2(0.56 * aspect, 0.08), 0.019, 3.1, 1.0);
  stars += star(starSpace, float2(0.70 * aspect, 0.22), 0.014, 4.4, 3.0);
  stars += star(starSpace, float2(0.20 * aspect, 0.44), 0.018, 2.2, 4.0);
  stars += star(starSpace, float2(0.62 * aspect, 0.50), 0.020, 5.0, 5.0);
  stars += star(starSpace, float2(0.92 * aspect, 0.48), 0.015, 0.9, 6.0);
  colour += half3(0.97, 0.85, 0.40) * stars;

  // The crescent moon, top right, rises with the reveal.
  float2 moonCentre = float2(0.86 * aspect, 0.13 + 0.03 * (1.0 - reveal));
  float moonDisc = 1.0 - smoothstep(0.052, 0.058, length(starSpace - moonCentre));
  float bite = 1.0 - smoothstep(0.044, 0.050, length(starSpace - moonCentre - float2(-0.024, -0.012)));
  float moonGlow = exp(-length(starSpace - moonCentre) / 0.05) * 0.5;
  float moonRings = (0.5 + 0.5 * sin(length(starSpace - moonCentre) * 120.0 - time * 0.5)) *
    exp(-length(starSpace - moonCentre) / 0.09) * 0.25;
  colour += half3(0.95, 0.65, 0.25) * (max(moonDisc - bite, 0.0) * 1.2 + moonGlow + moonRings) * reveal;

  // Night gathers behind the brand (fixed at top 92–190 pt, left side) so its cream
  // text keeps at least 4.5:1 contrast even when a pale swirl passes behind it.
  float brandShade = (1.0 - smoothstep(0.6, 0.95, uv.x)) * smoothstep(60.0, 100.0, fragCoord.y) *
    (1.0 - smoothstep(190.0, 230.0, fragCoord.y));
  colour = mix(colour, deep, 0.62 * brandShade);

  // Fades into the map below, and in from the night during the reveal.
  float alpha = (1.0 - smoothstep(0.55, 1.0, uv.y)) * smoothstep(0.0, 0.6, reveal);
  return half4(colour * alpha, alpha);
}
`);

function makeSky(source: string) {
  try {
    return Skia.RuntimeEffect.Make(source);
  } catch (problem) {
    console.warn("Starry Night sky shader failed to compile", problem);
    return null;
  }
}

// Where a finger is and how strongly it stirs the sky (0 to 1), plus the phone's tilt
// (-1 to 1 on each axis). The screen writes these; the shader reads them every frame.
export type SkyInputs = {
  touchX: SharedValue<number>;
  touchY: SharedValue<number>;
  touchAmount: SharedValue<number>;
  tiltX: SharedValue<number>;
  tiltY: SharedValue<number>;
};

export function useSkyInputs(): SkyInputs {
  const touchX = useSharedValue(0);
  const touchY = useSharedValue(0);
  const touchAmount = useSharedValue(0);
  const tiltX = useSharedValue(0);
  const tiltY = useSharedValue(0);
  // One object for the screen's lifetime, so effects that depend on it run once.
  return useMemo(
    () => ({ touchX, touchY, touchAmount, tiltX, tiltY }),
    [touchX, touchY, touchAmount, tiltX, tiltY],
  );
}

// The sky's share of the screen height; the map shows through its faded lower part.
const skyHeight = 0.62;
// Painted at this moment when Reduce Motion is on: swirls turned, every star lit.
const stillTime = 14;

export default function StarryNightSky({
  inputs,
  moving,
  reduceMotion,
}: {
  inputs: SkyInputs;
  // The paint drifts behind the welcome card. While a form is open it slows to a stop,
  // so typing never competes with it.
  moving: boolean;
  reduceMotion: boolean;
}) {
  const { width, height } = useWindowDimensions();
  const canvasHeight = Math.round(height * skyHeight);
  const time = useSharedValue(stillTime);
  const speed = useSharedValue(1);
  const reveal = useSharedValue(0);

  // Night first, then the sky fades in and the stars ignite one by one (1.6 s).
  useEffect(() => {
    reveal.set(reduceMotion ? 1 : withTiming(1, { duration: 1600, easing: Easing.out(Easing.cubic) }));
  }, [reduceMotion, reveal]);

  const clock = useFrameCallback((frame) => {
    time.set(time.get() + ((frame.timeSincePreviousFrame ?? 16) / 1000) * speed.get());
  }, false);
  // Behind a form the paint slows to a stop over 700 ms, then the clock stops, so the
  // sky draws nothing more until the welcome card comes back.
  useEffect(() => {
    if (reduceMotion) {
      clock.setActive(false);
      time.set(stillTime);
      return;
    }
    speed.set(withTiming(moving ? 1 : 0, { duration: 700, easing: Easing.inOut(Easing.sin) }));
    if (moving) {
      clock.setActive(true);
      return;
    }
    const stop = setTimeout(() => clock.setActive(false), 700);
    return () => clearTimeout(stop);
  }, [moving, reduceMotion, clock, speed, time]);

  const uniforms = useDerivedValue(() => ({
    resolution: [width, canvasHeight],
    time: time.get(),
    reveal: reveal.get(),
    touch: [inputs.touchX.get(), inputs.touchY.get()],
    touchAmount: reduceMotion ? 0 : inputs.touchAmount.get(),
    tilt: reduceMotion ? [0, 0] : [inputs.tiltX.get(), inputs.tiltY.get()],
  }));

  if (!sky) return null;
  return (
    <Canvas
      pointerEvents="none"
      accessible={false}
      importantForAccessibility="no-hide-descendants"
      style={[styles.sky, { height: canvasHeight }]}
    >
      <Fill>
        <Shader source={sky} uniforms={uniforms} />
      </Fill>
    </Canvas>
  );
}

const styles = StyleSheet.create({
  sky: { position: "absolute", top: 0, left: 0, right: 0 },
});

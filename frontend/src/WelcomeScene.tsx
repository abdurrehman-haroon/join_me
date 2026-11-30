import {
  Camera,
  GeoJSONSource,
  Layer,
  Map,
  type CameraRef,
  type StyleSpecification,
} from "@maplibre/maplibre-react-native";
import { useEffect, useRef, useState } from "react";
import { PanResponder, StyleSheet, View } from "react-native";
import { loadSkinnedMapStyle, mapStyleURL, type Coordinates } from "./exploreMap";

// The living background of the sign-in screens: Lahore in 3D at night, under the
// Starry Night sky (StarryNightSky.tsx), the camera touring places
// from the seeded catalogue where someone might drop a pin and say "join me", tilted low
// over the extruded buildings.
// Signed-out phones cannot call our API, so these spots are built in. Only the camera
// moves; markers and layers stay still (see docs/explore-performance.md).

// `plan` is something a person might ask company for there.
export type TourStop = { name: string; plan: string; center: Coordinates };

export const tourStops: TourStop[] = [
  { name: "CBTL · Gulberg", plan: "Coffee and a chat", center: [74.35, 31.51] },
  { name: "Alhamra Cultural Complex", plan: "A play tonight", center: [74.332, 31.51] },
  { name: "Gaddafi Stadium", plan: "The cricket match", center: [74.33346, 31.51336] },
  { name: "Jilani Park", plan: "A picnic in the sun", center: [74.33656, 31.54388] },
  { name: "Model Town Park", plan: "An evening walk", center: [74.32623, 31.48449] },
  { name: "Packages Mall", plan: "A movie night", center: [74.35664, 31.47139] },
];

// Time on each stop, and how long the flight between two stops takes.
const stopDuration = 7000;
const flightDuration = 6200;

const spots: GeoJSON.FeatureCollection<GeoJSON.Point> = {
  type: "FeatureCollection",
  features: tourStops.map((stop) => ({
    type: "Feature",
    properties: { name: stop.name },
    geometry: { type: "Point", coordinates: stop.center },
  })),
};
const route: GeoJSON.FeatureCollection<GeoJSON.LineString> = {
  type: "FeatureCollection",
  features: [
    {
      type: "Feature",
      properties: {},
      geometry: {
        type: "LineString",
        coordinates: [...tourStops, tourStops[0]].map((stop) => stop.center),
      },
    },
  ],
};

export default function WelcomeScene({
  reduceMotion,
  touring,
  onStop,
}: {
  reduceMotion: boolean;
  // The camera tours only behind the welcome card. While a form is open it holds
  // still, so typing never competes with drawing a moving 3D city.
  touring: boolean;
  // Reports the stop the camera is flying to, so the screen can name it.
  onStop: (stop: TourStop) => void;
}) {
  const camera = useRef<CameraRef>(null);
  const [mapStyle, setMapStyle] = useState<StyleSpecification | null>(null);
  const [mapLoaded, setMapLoaded] = useState(false);
  const [mapFailed, setMapFailed] = useState(false);
  const [stopIndex, setStopIndex] = useState(0);
  // A finger orbiting the camera pauses the tour; it resumes from the same stop.
  const [dragging, setDragging] = useState(false);
  const bearing = useRef(-20);

  useEffect(() => {
    const controller = new AbortController();
    loadSkinnedMapStyle(mapStyleURL, controller.signal, "night")
      .then(setMapStyle)
      .catch(() => {
        if (!controller.signal.aborted) setMapFailed(true);
      });
    return () => controller.abort();
  }, []);

  // Each stop turns the camera a further 70°, so the city keeps revolving.
  useEffect(() => {
    if (!mapLoaded) return;
    const stop = tourStops[stopIndex];
    onStop(stop);
    bearing.current = -20 + stopIndex * 70;
    const target = { center: stop.center, zoom: 15.7, pitch: 60, bearing: bearing.current };
    if (reduceMotion) camera.current?.jumpTo(target);
    else camera.current?.flyTo({ ...target, duration: flightDuration });
    if (dragging || !touring) return;
    const timer = setTimeout(
      () => setStopIndex((index) => (index + 1) % tourStops.length),
      reduceMotion ? stopDuration * 2 : stopDuration,
    );
    return () => clearTimeout(timer);
  }, [mapLoaded, stopIndex, reduceMotion, dragging, touring, onStop]);

  // Dragging sideways orbits the camera around the stop in view. The responder only
  // stores callbacks; they run on touches, not during render.
  /* eslint-disable react-hooks/refs */
  const orbit = PanResponder.create({
    onMoveShouldSetPanResponder: (_, drag) =>
      touring && Math.abs(drag.dx) > 10 && Math.abs(drag.dx) > Math.abs(drag.dy),
    onPanResponderGrant: () => setDragging(true),
    onPanResponderMove: (_, drag) => {
      camera.current?.easeTo({
        center: tourStops[stopIndex].center,
        zoom: 15.7,
        pitch: 60,
        bearing: bearing.current - drag.dx * 0.35,
        duration: 60,
        easing: "linear",
      });
    },
    onPanResponderRelease: (_, drag) => {
      bearing.current -= drag.dx * 0.35;
      setDragging(false);
    },
    onPanResponderTerminate: () => setDragging(false),
  });
  /* eslint-enable react-hooks/refs */

  if (!mapStyle || mapFailed) return null;
  return (
    <View style={StyleSheet.absoluteFill} {...orbit.panHandlers}>
      <Map
        mapStyle={mapStyle}
        style={StyleSheet.absoluteFill}
        dragPan={false}
        touchZoom={false}
        touchRotate={false}
        touchPitch={false}
        doubleTapHoldZoom={false}
        compass={false}
        scaleBar={false}
        attributionPosition={{ top: 54, right: 8 }}
        logoPosition={{ top: 54, right: 40 }}
        onDidFinishLoadingMap={() => setMapLoaded(true)}
        onDidFailLoadingMap={() => setMapFailed(true)}
      >
        <Camera
          ref={camera}
          initialViewState={{ center: [74.37, 31.49], zoom: 11.5, pitch: 40, bearing: -20 }}
        />
        <GeoJSONSource id="welcome-route" data={route}>
          <Layer
            id="welcome-route-glow"
            type="line"
            paint={{ "line-color": "#F4D35E", "line-width": 10, "line-opacity": 0.2, "line-blur": 5 }}
          />
          <Layer
            id="welcome-route-line"
            type="line"
            paint={{
              "line-color": "#F4D35E",
              "line-width": 2.5,
              "line-opacity": 0.9,
              "line-dasharray": [1.5, 1.2],
            }}
          />
        </GeoJSONSource>
        <GeoJSONSource id="welcome-spots" data={spots}>
          <Layer
            id="welcome-spot-halo"
            type="circle"
            paint={{ "circle-radius": 38, "circle-color": "#F4D35E", "circle-opacity": 0.22, "circle-blur": 0.9 }}
          />
          <Layer
            id="welcome-spot-dot"
            type="circle"
            paint={{
              "circle-radius": 7,
              "circle-color": "#FFF4C2",
              "circle-stroke-color": "#F4D35E",
              "circle-stroke-width": 3,
            }}
          />
        </GeoJSONSource>
      </Map>
    </View>
  );
}

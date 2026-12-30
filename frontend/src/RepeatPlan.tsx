import { useEffect, useRef, useState } from "react";
import { ActivityIndicator, Alert, StyleSheet, View } from "react-native";
import Celebration from "./Celebration";
import EventForm, { type RepeatedPlan } from "./EventForm";
import { explore as theme } from "./ExploreCards";
import { useShowOnMap } from "./showOnMap";

type OldPlan = Omit<RepeatedPlan, "people" | "can_use_place"> & {
  participants: { id: string }[];
  viewer: { id: string | null; can_use_place: boolean };
};

// "Do it again": loads the old plan, opens the form filled in from it, then celebrates
// and lands on the new plan like any other. Render it at the root of a screen.
export default function RepeatPlan({
  eventID,
  apiURL,
  entry,
  onClose,
}: {
  eventID: string;
  apiURL: string;
  entry: "repeat_past_list" | "repeat_details" | "repeat_happening";
  onClose: () => void;
}) {
  const showOnMap = useShowOnMap();
  const [plan, setPlan] = useState<RepeatedPlan | null>(null);
  const [created, setCreated] = useState<{
    id: string;
    interactionID: string;
  } | null>(null);
  // The latest onClose for the load, which runs once.
  const closeLater = useRef(onClose);
  useEffect(() => {
    closeLater.current = onClose;
  });

  useEffect(() => {
    let active = true;
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 12000);
    fetch(`${apiURL}/events/${eventID}`, { signal: controller.signal })
      .then((response) =>
        response.ok ? response.json() : Promise.reject(new Error()),
      )
      .then((old: OldPlan) => {
        if (!active) return;
        setPlan({
          ...old,
          people: old.participants.filter(
            (person) => person.id !== old.viewer.id,
          ).length,
          can_use_place: old.viewer.can_use_place,
        });
      })
      .catch(() => {
        if (!active) return;
        Alert.alert(
          "Could not open that plan",
          "Check your connection and try again.",
        );
        closeLater.current();
      })
      .finally(() => clearTimeout(timeout));
    return () => {
      active = false;
      clearTimeout(timeout);
      controller.abort();
    };
  }, [apiURL, eventID]);

  if (created)
    return (
      <Celebration
        apiURL={apiURL}
        eventID={created.id}
        referrerInteractionID={created.interactionID}
        onClose={(_, event) => {
          onClose();
          if (event) showOnMap({ event, referrer: created.interactionID });
        }}
      />
    );
  if (plan)
    return (
      <EventForm
        repeat={plan}
        place={plan.can_use_place ? plan.place : undefined}
        spots={plan.spot ? [plan.spot] : []}
        entry={entry}
        apiURL={apiURL}
        onClose={onClose}
        onSaved={(saved) => (saved ? setCreated(saved) : onClose())}
      />
    );
  return (
    <View style={styles.loading}>
      <ActivityIndicator color={theme.red} />
    </View>
  );
}

const styles = StyleSheet.create({
  loading: {
    ...StyleSheet.absoluteFill,
    alignItems: "center",
    justifyContent: "center",
    backgroundColor: "rgba(250, 245, 231, 0.7)",
    zIndex: 10,
  },
});

import { useEffect, useState } from "react";
import {
  ActivityIndicator,
  AppState,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  View,
} from "react-native";
import EventDetails, { type EventSummary } from "./EventDetails";
import RepeatPlan from "./RepeatPlan";
import { formatClock, isHappeningNow } from "./planTimes";

const apiURL = process.env.EXPO_PUBLIC_API_URL ?? "http://localhost:8080";
type EventPage = { events: EventSummary[]; next_offset: number | null };

function EventSection({
  section,
  onSelect,
  onRepeat,
}: {
  section: "upcoming" | "past";
  onSelect: (id: string) => void;
  onRepeat?: (id: string) => void;
}) {
  const [events, setEvents] = useState<EventSummary[]>([]);
  // When the list arrived, for "Happening now".
  const [loadedAt, setLoadedAt] = useState(0);
  const [offset, setOffset] = useState(0);
  const [nextOffset, setNextOffset] = useState<number | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [retry, setRetry] = useState(0);
  useEffect(() => {
    let active = true;
    const controller = new AbortController();
    const timeout = setTimeout(() => controller.abort(), 12000);
    async function load() {
      try {
        const response = await fetch(
          `${apiURL}/me/events?section=${section}&offset=${offset}`,
          { signal: controller.signal },
        );
        if (!response.ok)
          throw new Error(
            (await response.text()).trim() || "Could not load your events.",
          );
        const page: EventPage = await response.json();
        if (active) {
          setEvents((current) =>
            offset === 0
              ? page.events
              : [
                  ...current,
                  ...page.events.filter(
                    (event) =>
                      !current.some((existing) => existing.id === event.id),
                  ),
                ],
          );
          setLoadedAt(Date.now());
          setNextOffset(page.next_offset);
        }
      } catch (failure) {
        if (active)
          setError(
            failure instanceof Error
              ? failure.message
              : "Could not load your events.",
          );
      } finally {
        clearTimeout(timeout);
        if (active) setLoading(false);
      }
    }
    void load();
    return () => {
      active = false;
      clearTimeout(timeout);
      controller.abort();
    };
  }, [section, offset, retry]);
  return (
    <View style={styles.section}>
      <Text style={styles.heading}>
        {section === "upcoming" ? "Upcoming" : "Past"}
      </Text>
      {section === "past" && (
        <Text style={styles.muted}>
          Cancelled events and ones that have finished.
        </Text>
      )}
      {events.map((event) => (
        <View key={event.id} style={styles.card}>
          <Pressable
            accessibilityRole="button"
            onPress={() => onSelect(event.id)}
            style={styles.cardText}
          >
            <Text style={styles.kicker}>
              {event.type.toUpperCase()} ·{" "}
              {isHappeningNow(event, loadedAt)
                ? "HAPPENING NOW"
                : section === "past" && event.status.slug === "scheduled"
                  ? "FINISHED"
                  : event.status.name.toUpperCase()}
            </Text>
            <Text style={styles.title}>{event.title}</Text>
            <Text style={styles.body}>{event.place.name}</Text>
            <Text style={styles.body}>
              {new Date(event.starts_at).toLocaleString([], {
                month: "short",
                day: "numeric",
                hour: "numeric",
                minute: "2-digit",
              })}{" "}
              – {formatClock(event.ends_at)}
            </Text>
            <Text style={styles.muted}>
              Hosted by {event.host.display_name} · {event.participant_count}/
              {event.capacity} participants
            </Text>
          </Pressable>
          {onRepeat && (
            <Pressable
              accessibilityRole="button"
              accessibilityLabel={`Do ${event.title} again`}
              onPress={() => onRepeat(event.id)}
              style={styles.again}
            >
              <Text style={styles.againText}>Do it again</Text>
            </Pressable>
          )}
        </View>
      ))}
      {loading && <ActivityIndicator color="#E3342F" />}
      {!!error && (
        <View style={{ gap: 12 }}>
          <Text accessibilityRole="alert" style={styles.body}>
            {error}
          </Text>
          <Pressable
            accessibilityRole="button"
            onPress={() => {
              setLoading(true);
              setError("");
              setRetry((value) => value + 1);
            }}
          >
            <Text style={styles.action}>Try again</Text>
          </Pressable>
        </View>
      )}
      {!loading && !error && events.length === 0 && (
        <Text style={styles.muted}>
          No {section} events. Events you host or join appear here.
        </Text>
      )}
      {!loading && !error && nextOffset !== null && (
        <Pressable
          accessibilityRole="button"
          onPress={() => {
            setLoading(true);
            setError("");
            setOffset(nextOffset);
          }}
        >
          <Text style={styles.action}>Load more</Text>
        </Pressable>
      )}
    </View>
  );
}

export default function YourEvents({
  embedded = false,
}: {
  // Inside the You tab, which shows its own title.
  embedded?: boolean;
}) {
  const [eventID, setEventID] = useState<string | null>(null);
  // Kept out here: the lists start over whenever the app comes back into view.
  const [repeatingID, setRepeatingID] = useState<string | null>(null);
  const [refresh, setRefresh] = useState(0);
  useEffect(() => {
    const subscription = AppState.addEventListener("change", (state) => {
      if (state === "active") setRefresh((value) => value + 1);
    });
    return () => subscription.remove();
  }, []);
  return (
    <View style={styles.root}>
      <ScrollView
        contentContainerStyle={[styles.content, embedded && styles.embedded]}
      >
        <View style={styles.header}>
          {!embedded && <Text style={styles.pageTitle}>Your events</Text>}
          <Pressable
            accessibilityRole="button"
            onPress={() => setRefresh((value) => value + 1)}
            style={{ padding: 12 }}
          >
            <Text style={styles.action}>Refresh</Text>
          </Pressable>
        </View>
        <Text style={styles.muted}>
          Using the demo user · events you host or have joined
        </Text>
        <EventSection
          key={`upcoming-${refresh}`}
          section="upcoming"
          onSelect={setEventID}
        />
        <EventSection
          key={`past-${refresh}`}
          section="past"
          onSelect={setEventID}
          onRepeat={setRepeatingID}
        />
      </ScrollView>
      {repeatingID && (
        <RepeatPlan
          key={repeatingID}
          eventID={repeatingID}
          apiURL={apiURL}
          entry="repeat_past_list"
          onClose={() => setRepeatingID(null)}
        />
      )}
      {eventID && (
        <EventDetails
          key={eventID}
          id={eventID}
          apiURL={apiURL}
          closeLabel="Back to events"
          source="your_events"
          onClose={() => {
            setEventID(null);
            setRefresh((value) => value + 1);
          }}
          onEventChanged={() => setRefresh((value) => value + 1)}
        />
      )}
    </View>
  );
}
const styles = StyleSheet.create({
  root: { flex: 1, backgroundColor: "#FAF5E7" },
  content: {
    paddingHorizontal: 24,
    paddingTop: 64,
    paddingBottom: 120,
    gap: 20,
  },
  embedded: { paddingTop: 8 },
  header: {
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "space-between",
  },
  pageTitle: {
    fontFamily: "BarlowCondensed_800ExtraBold",
    fontSize: 48,
    color: "#203E30",
  },
  heading: { fontSize: 24, fontFamily: "DMSans_700Bold", color: "#203E30" },
  section: { gap: 16, marginTop: 12 },
  card: {
    borderRadius: 20,
    backgroundColor: "#FFF8E8",
    padding: 20,
    gap: 10,
    borderWidth: 1,
    borderColor: "#D2D9B8",
  },
  cardText: { gap: 10 },
  again: {
    alignSelf: "flex-start",
    backgroundColor: "#203E30",
    borderRadius: 22,
    paddingHorizontal: 18,
    paddingVertical: 12,
  },
  againText: { color: "#FFF8E8", fontSize: 14, fontFamily: "DMSans_700Bold" },
  title: {
    fontFamily: "BarlowCondensed_800ExtraBold",
    fontSize: 32,
    color: "#203E30",
  },
  kicker: {
    fontSize: 12,
    fontFamily: "DMSans_700Bold",
    letterSpacing: 1,
    color: "#E3342F",
  },
  body: { fontSize: 16, color: "#203E30", fontFamily: "DMSans_400Regular" },
  muted: {
    fontSize: 14,
    color: "#798268",
    lineHeight: 21,
    fontFamily: "DMSans_400Regular",
  },
  action: { color: "#203E30", fontSize: 16, fontFamily: "DMSans_700Bold" },
});

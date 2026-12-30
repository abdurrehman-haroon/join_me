import { useEffect, useState } from "react";
import {
  ActivityIndicator,
  FlatList,
  Pressable,
  StyleSheet,
  Text,
  View,
} from "react-native";
import { OpenedHappening } from "./EventDetails";
import { explore as theme, formatStart } from "./ExploreCards";
import {
  headline,
  messagePreview,
  noticeTarget,
  timeAgo,
  tipFor,
  type Chat,
  type HappeningLine,
  type HappeningPage,
  type HappeningTarget,
} from "./happenings";
import { useHappenings, useHoldBanners } from "./HappeningsProvider";
import { ShareButtons, useShareEvent, type ShareVia } from "./share";

const apiURL = process.env.EXPO_PUBLIC_API_URL ?? "http://localhost:8080";

// Two lists: updates about your plans, and their chats. Looking at Updates clears its count
// while lines stay bold until tapped; a chat's count clears when it is opened.
export default function HappeningsScreen() {
  const { page, chats, loadedAt, error, reload, markSeen, markAllRead, open } =
    useHappenings();
  const unseen = page?.unseen_count ?? 0;
  const unreadChats = chats?.unread_chats ?? 0;
  // Land on whichever list the red count was about; Updates when both or neither.
  const [view, setView] = useState<"updates" | "chats">(
    unseen === 0 && unreadChats > 0 ? "chats" : "updates",
  );
  const [older, setOlder] = useState<HappeningPage[]>([]);
  const [loadingOlder, setLoadingOlder] = useState(false);
  const [olderError, setOlderError] = useState("");
  const shareEvent = useShareEvent();
  // Which line is open in place, to show its people or ways to share, and the tap that opened it.
  const [expanded, setExpanded] = useState<{
    id: string;
    interactionID: string;
  } | null>(null);
  const [opened, setOpened] = useState<HappeningTarget | null>(null);
  // News appears right here, so a banner would only repeat it.
  useHoldBanners(opened ? null : "all");

  // Your own joining, leaving and posting sends you no nudge, so look again on arrival
  // and after coming back from a plan.
  useEffect(() => {
    if (!opened) reload();
    // reload changes with every refresh; only arriving here should fetch again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [opened]);

  const newest = page?.sequence;
  const lookingAtUpdates = view === "updates" && !opened;
  useEffect(() => {
    if (lookingAtUpdates && unseen > 0 && newest) markSeen(newest);
    // markSeen changes with every page; only a new count or number should save again.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [lookingAtUpdates, unseen, newest]);

  // Older pages stay as they were loaded; the live first page wins where they overlap.
  const lines = [...(page?.happenings ?? [])];
  for (const earlier of older)
    for (const line of earlier.happenings)
      if (!lines.some((existing) => existing.ids.includes(line.id)))
        lines.push(line);
  const nextBefore = older.length
    ? older[older.length - 1].next_before
    : page?.next_before;

  async function loadOlder() {
    setLoadingOlder(true);
    setOlderError("");
    try {
      const response = await fetch(
        `${apiURL}/me/happenings?before=${nextBefore}`,
      );
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      const earlier: HappeningPage = await response.json();
      setOlder((current) => [...current, earlier]);
    } catch {
      setOlderError("Could not load earlier updates.");
    } finally {
      setLoadingOlder(false);
    }
  }

  function openLine(line: HappeningLine) {
    if (expanded?.id === line.id) {
      setExpanded(null);
      return;
    }
    const notice = { type: "update" as const, line };
    const interactionID = open(notice, "list");
    // A line about several people opens to show them, and an empty plan's to share it;
    // the plan is one more tap.
    if (line.people.length > 1 || tipFor(line, loadedAt))
      setExpanded({ id: line.id, interactionID });
    else
      setOpened({
        type: noticeTarget(notice),
        event: line.event,
        referrer: interactionID,
      });
  }

  function openChat(chat: Chat) {
    // Only a chat with something new counts as opening a notification.
    const referrer =
      chat.last_message && chat.unread_count > 0
        ? open({ type: "message", chat, message: chat.last_message }, "list")
        : undefined;
    setOpened({ type: "chat", event: chat.event, referrer });
  }

  const problem = error ? (
    <View style={styles.note}>
      <Text accessibilityRole="alert" style={styles.body}>
        {error}
      </Text>
      <Pressable accessibilityRole="button" onPress={reload}>
        <Text style={styles.action}>Try again</Text>
      </Pressable>
    </View>
  ) : null;

  return (
    <View style={styles.root}>
      <View style={styles.header}>
        <Text style={styles.title}>Happenings</Text>
        {view === "updates" && page && lines.some((line) => !line.read) && (
          <Pressable
            accessibilityRole="button"
            hitSlop={10}
            onPress={() => {
              setOlder([]);
              markAllRead(page.sequence);
            }}
          >
            <Text style={styles.action}>Mark all read</Text>
          </Pressable>
        )}
      </View>
      <View style={styles.switch} accessibilityRole="tablist">
        <SwitchButton
          label="Updates"
          count={lookingAtUpdates ? 0 : unseen}
          selected={view === "updates"}
          onPress={() => setView("updates")}
        />
        <SwitchButton
          label="Chats"
          count={unreadChats}
          selected={view === "chats"}
          onPress={() => setView("chats")}
        />
      </View>
      {view === "chats" ? (
        <FlatList
          key="chats"
          data={chats?.chats ?? []}
          keyExtractor={(chat) => chat.event.id}
          contentContainerStyle={styles.content}
          renderItem={({ item: chat }) => (
            <ChatRow
              chat={chat}
              now={loadedAt}
              onPress={() => openChat(chat)}
            />
          )}
          ListHeaderComponent={problem}
          ListEmptyComponent={
            chats ? (
              <View style={styles.note}>
                <Text style={styles.emptyTitle}>No chats yet</Text>
                <Text style={styles.body}>
                  Make or join a plan and its chat shows up here.
                </Text>
              </View>
            ) : error ? null : (
              <ActivityIndicator color={theme.red} />
            )
          }
        />
      ) : (
        <FlatList
          key="updates"
          data={lines}
          keyExtractor={(line) => line.id}
          contentContainerStyle={styles.content}
          renderItem={({ item: line }) => (
            <Line
              line={line}
              now={loadedAt}
              expanded={expanded?.id === line.id}
              onPress={() => openLine(line)}
              onShare={(via) =>
                expanded &&
                shareEvent(
                  {
                    id: line.event.id,
                    title: line.event.title,
                    starts_at: line.event.starts_at,
                    available_spots: line.event.available_spots,
                    place: { name: line.event.place_name },
                  },
                  via,
                  "happenings",
                  expanded.interactionID,
                )
              }
              onOpenPlan={() =>
                expanded &&
                setOpened({
                  type: "plan",
                  event: line.event,
                  referrer: expanded.interactionID,
                })
              }
            />
          )}
          ListHeaderComponent={problem}
          ListEmptyComponent={
            page ? (
              <View style={styles.note}>
                <Text style={styles.emptyTitle}>Nothing yet</Text>
                <Text style={styles.body}>
                  When someone joins your plan, or a plan you&apos;re in
                  changes, you&apos;ll see it here.
                </Text>
              </View>
            ) : error ? null : (
              <ActivityIndicator color={theme.red} />
            )
          }
          ListFooterComponent={
            nextBefore ? (
              <View style={styles.note}>
                {!!olderError && <Text style={styles.body}>{olderError}</Text>}
                <Pressable
                  accessibilityRole="button"
                  disabled={loadingOlder}
                  onPress={() => void loadOlder()}
                >
                  <Text style={styles.action}>
                    {loadingOlder ? "Loading…" : "Show earlier"}
                  </Text>
                </Pressable>
              </View>
            ) : null
          }
        />
      )}
      {opened && (
        <OpenedHappening
          key={opened.referrer ?? opened.event.id}
          target={opened}
          closeLabel="Back to happenings"
          onClose={() => setOpened(null)}
        />
      )}
    </View>
  );
}

function SwitchButton({
  label,
  count,
  selected,
  onPress,
}: {
  label: string;
  count: number;
  selected: boolean;
  onPress: () => void;
}) {
  return (
    <Pressable
      accessibilityRole="tab"
      accessibilityState={{ selected }}
      accessibilityLabel={count ? `${label}, ${count} new` : label}
      onPress={onPress}
      style={[styles.switchButton, selected && styles.switchSelected]}
    >
      <Text style={[styles.switchText, selected && styles.switchTextSelected]}>
        {label}
      </Text>
      {count > 0 && <Count count={count} />}
    </Pressable>
  );
}

function Count({ count }: { count: number }) {
  return (
    <View style={styles.count}>
      <Text style={styles.countText}>{count > 99 ? "99+" : count}</Text>
    </View>
  );
}

function ChatRow({
  chat,
  now,
  onPress,
}: {
  chat: Chat;
  now: number;
  onPress: () => void;
}) {
  const { event, last_message: message, unread_count: unread } = chat;
  const preview = message ? messagePreview(message) : "No messages yet";
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityLabel={`${event.title}. ${unread ? `${unread} unread. ` : ""}${preview}`}
      onPress={onPress}
      style={[styles.line, styles.lineTap, unread > 0 && styles.unreadLine]}
    >
      <View style={styles.lineText}>
        <Text style={styles.chatTitle} numberOfLines={1}>
          {event.title}
        </Text>
        <Text
          style={[styles.preview, unread > 0 && styles.unread]}
          numberOfLines={1}
        >
          {preview}
        </Text>
        <Text style={styles.plan} numberOfLines={1}>
          {event.status === "cancelled"
            ? "Cancelled"
            : formatStart(event.starts_at)}{" "}
          · {event.place_name}
        </Text>
      </View>
      <View style={styles.chatSide}>
        {message && (
          <Text style={styles.age}>{timeAgo(message.created_at, now)}</Text>
        )}
        {unread > 0 && <Count count={unread} />}
      </View>
    </Pressable>
  );
}

function Line({
  line,
  now,
  expanded,
  onPress,
  onShare,
  onOpenPlan,
}: {
  line: HappeningLine;
  now: number;
  expanded: boolean;
  onPress: () => void;
  onShare: (via: ShareVia) => void;
  onOpenPlan: () => void;
}) {
  const text = headline(line, formatStart, now);
  const tip = tipFor(line, now);
  return (
    <View style={[styles.line, !line.read && styles.unreadLine]}>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel={`${line.read ? "" : "Unread. "}${text}, ${line.event.title}${tip ? `. ${tip}` : ""}`}
        accessibilityState={
          line.people.length > 1 || tip ? { expanded } : undefined
        }
        onPress={onPress}
        style={styles.lineTap}
      >
        <View style={[styles.dot, line.read && styles.readDot]} />
        <View style={styles.lineText}>
          <Text style={[styles.headline, !line.read && styles.unread]}>
            {text}
          </Text>
          <Text style={styles.plan} numberOfLines={1}>
            {line.event.title} · {line.event.place_name}
          </Text>
          {tip && <Text style={styles.tip}>{tip}</Text>}
        </View>
        <Text style={styles.age}>{timeAgo(line.created_at, now)}</Text>
      </Pressable>
      {expanded && (
        <View style={styles.people}>
          {line.people.map((person) => (
            <View key={`${person.id}-${person.at}`} style={styles.person}>
              <Text style={styles.personName}>{person.display_name}</Text>
              <Text style={styles.age}>{formatStart(person.at)}</Text>
            </View>
          ))}
          {tip && <ShareButtons compact onShare={onShare} />}
          <Pressable
            accessibilityRole="button"
            onPress={onOpenPlan}
            style={styles.seePlan}
          >
            <Text style={styles.seePlanText}>See the plan</Text>
          </Pressable>
        </View>
      )}
    </View>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1, backgroundColor: theme.paper },
  header: {
    paddingHorizontal: 24,
    paddingTop: 60,
    paddingBottom: 14,
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "space-between",
  },
  title: {
    fontFamily: theme.display,
    fontSize: 46,
    lineHeight: 48,
    color: theme.ink,
  },
  switch: {
    flexDirection: "row",
    gap: 8,
    paddingHorizontal: 20,
    paddingBottom: 14,
  },
  switchButton: {
    flex: 1,
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "center",
    gap: 8,
    minHeight: 44,
    borderRadius: 22,
    borderWidth: 1,
    borderColor: theme.line,
  },
  switchSelected: { backgroundColor: theme.ink, borderColor: theme.ink },
  switchText: { fontFamily: theme.bodyBold, fontSize: 15, color: theme.ink },
  switchTextSelected: { color: theme.cream },
  count: {
    minWidth: 22,
    height: 22,
    borderRadius: 11,
    paddingHorizontal: 6,
    alignItems: "center",
    justifyContent: "center",
    backgroundColor: theme.red,
  },
  countText: {
    fontFamily: theme.bodyBold,
    fontSize: 12,
    lineHeight: 15,
    color: theme.cream,
  },
  chatTitle: { fontFamily: theme.bodyBold, fontSize: 16, color: theme.ink },
  preview: { fontFamily: theme.body, fontSize: 14, color: theme.ink },
  chatSide: { alignItems: "flex-end", gap: 6 },
  action: { fontFamily: theme.bodyBold, fontSize: 14, color: theme.ink },
  content: { paddingHorizontal: 20, paddingBottom: 60, gap: 10 },
  note: { padding: 12, gap: 12 },
  emptyTitle: { fontFamily: theme.display, fontSize: 30, color: theme.ink },
  body: {
    fontFamily: theme.body,
    fontSize: 15,
    lineHeight: 22,
    color: theme.muted,
  },
  line: {
    borderRadius: 18,
    borderWidth: 1,
    borderColor: theme.line,
    backgroundColor: theme.paper,
  },
  unreadLine: { backgroundColor: theme.cream },
  lineTap: {
    flexDirection: "row",
    alignItems: "flex-start",
    gap: 12,
    padding: 16,
  },
  dot: {
    width: 9,
    height: 9,
    borderRadius: 5,
    marginTop: 7,
    backgroundColor: theme.red,
  },
  readDot: { backgroundColor: theme.line },
  lineText: { flex: 1, gap: 3 },
  headline: {
    fontFamily: theme.body,
    fontSize: 16,
    lineHeight: 22,
    color: theme.ink,
  },
  unread: { fontFamily: theme.bodyBold },
  plan: { fontFamily: theme.body, fontSize: 13, color: theme.muted },
  tip: {
    fontFamily: theme.body,
    fontSize: 14,
    lineHeight: 20,
    color: theme.ink,
    marginTop: 4,
  },
  age: {
    fontFamily: theme.body,
    fontSize: 12,
    lineHeight: 22,
    color: theme.muted,
  },
  people: { paddingHorizontal: 16, paddingBottom: 16, paddingLeft: 37 },
  person: {
    flexDirection: "row",
    justifyContent: "space-between",
    paddingVertical: 7,
    borderTopWidth: 1,
    borderColor: theme.line,
  },
  personName: {
    fontFamily: theme.bodyMedium,
    fontSize: 15,
    color: theme.ink,
  },
  seePlan: {
    marginTop: 10,
    alignSelf: "flex-start",
    backgroundColor: theme.ink,
    borderRadius: 14,
    paddingHorizontal: 18,
    paddingVertical: 10,
  },
  seePlanText: { fontFamily: theme.bodyBold, fontSize: 14, color: theme.cream },
});

// What Happenings says and when a banner shows. Pure, so it can be tested without a phone.
export type HappeningKind =
  | "joined"
  | "left"
  | "full"
  | "nobody_in"
  | "starts_soon"
  | "changed"
  | "cancelled"
  | "do_it_again"
  | "repeated";

// What an empty plan's host is nudged to try. Keys match the server's sharing_tip.
const tips = {
  whatsapp: "Drop it in a WhatsApp group.",
  family: "Ask a cousin or a sibling to come along.",
  bring_one_more: "Bring one friend. It's easier to join when someone's in.",
  group_chat: "Post it in your uni or office group chat.",
  clearer_title: "Try a clearer title, so people know what to expect.",
  last_call: "Last call: message one person who'd say yes.",
};

export type HappeningEvent = {
  id: string;
  title: string;
  starts_at: string;
  place_name: string;
  status: string;
  is_host: boolean;
};

// One line in Updates: every unread happening of one kind on one plan.
export type HappeningLine = {
  id: string;
  ids: string[];
  sequence: string;
  kind: HappeningKind;
  // Only on nobody_in.
  tip: keyof typeof tips | null;
  read: boolean;
  created_at: string;
  starts_at_before: string | null;
  starts_at_after: string | null;
  event: HappeningEvent & { available_spots: number; host_name: string };
  // Who joined or left, newest first.
  people: { id: string; display_name: string; at: string }[];
};

export type HappeningPage = {
  sequence: string;
  unseen_count: number;
  next_before: string | null;
  happenings: HappeningLine[];
};

export type ChatMessage = {
  id: string;
  body: string;
  sequence: string;
  created_at: string;
  sender_name: string;
  from_you: boolean;
  from_host: boolean;
};
export type Chat = {
  event: HappeningEvent;
  unread_count: number;
  last_message: ChatMessage | null;
};
export type ChatsPage = { unread_chats: number; chats: Chat[] };

// What a banner or a tap is about: a line in Updates, or a chat's newest message.
export type Notice =
  | { type: "update"; line: HappeningLine }
  | { type: "message"; chat: Chat; message: ChatMessage };

// Where a tap leads; "repeat" is the form filled in from that plan. The referrer is the tap itself, when it was recorded.
export type HappeningTarget = {
  type: "plan" | "chat" | "repeat";
  event: HappeningEvent;
  referrer?: string;
};

export function noticeID(notice: Notice): string {
  return notice.type === "update" ? notice.line.id : notice.message.id;
}

export function noticeEvent(notice: Notice): HappeningEvent {
  return notice.type === "update" ? notice.line.event : notice.chat.event;
}

export function noticeTarget(notice: Notice): HappeningTarget["type"] {
  if (notice.type === "message") return "chat";
  return notice.line.kind === "do_it_again" ? "repeat" : "plan";
}

export function messagePreview(message: ChatMessage): string {
  const body = message.body.replace(/\s+/g, " ").trim();
  if (message.from_you) return `You: ${body}`;
  return `${message.sender_name}${message.from_host ? " (host)" : ""}: ${body}`;
}

export function headline(
  line: HappeningLine,
  formatTime: (startsAt: string) => string,
  now: number,
): string {
  const left = timeLeft(line.event.starts_at, now);
  // Someone who joined, left and joined again counts once.
  const names = [
    ...new Map(
      line.people.map((person) => [person.id, person.display_name]),
    ).values(),
  ];
  let who = names[0] ?? "Someone";
  if (names.length === 2) who = `${names[0]} and ${names[1]}`;
  if (names.length > 2) who = `${names[0]} and ${names.length - 1} others`;
  switch (line.kind) {
    case "joined":
      return `${who} joined`;
    case "left":
      return `${who} left, so a spot is open`;
    case "full":
      return line.event.is_host
        ? "Your plan is full"
        : "It's happening: every spot is taken";
    case "changed":
      return line.starts_at_before && line.starts_at_after
        ? `New time: ${formatTime(line.starts_at_after)} (was ${formatTime(line.starts_at_before)})`
        : "New time";
    case "cancelled":
      return "The host cancelled this plan";
    case "nobody_in":
      return left ? `Nobody's in yet · starts in ${left}` : "Nobody joined";
    case "starts_soon":
      return left ? `Starts in ${left}` : "Started";
    // The plan and place are always on the line below these.
    case "do_it_again":
      return "That's a wrap. Do it again?";
    case "repeated":
      return `${line.event.host_name} is doing this again · ${formatTime(line.event.starts_at)}`;
  }
}

// The tip to show under a line, while there is still time to act on it.
export function tipFor(line: HappeningLine, now: number): string | null {
  if (line.kind !== "nobody_in" || !line.tip) return null;
  return timeLeft(line.event.starts_at, now) ? (tips[line.tip] ?? null) : null;
}

// "45 minutes", "1½ hours", "3½ days"; null once it has started.
export function timeLeft(startsAt: string, now: number): string | null {
  const minutes = Math.round((new Date(startsAt).getTime() - now) / 60000);
  if (minutes <= 0) return null;
  if (minutes < 60) return minutes === 1 ? "1 minute" : `${minutes} minutes`;
  const toHalf = (halves: number) =>
    `${Math.floor(halves / 2)}${halves % 2 ? "½" : ""}`;
  if (minutes >= 48 * 60) return `${toHalf(Math.round(minutes / 720))} days`;
  const hours = toHalf(Math.round(minutes / 30));
  return hours === "1" ? "1 hour" : `${hours} hours`;
}

export function timeAgo(at: string, now: number): string {
  const minutes = Math.floor((now - new Date(at).getTime()) / 60000);
  if (minutes < 1) return "now";
  if (minutes < 60) return `${minutes}m`;
  if (minutes < 24 * 60) return `${Math.floor(minutes / 60)}h`;
  return `${Math.floor(minutes / (24 * 60))}d`;
}

// The line to announce when a fresh page arrives: the newest unread one the phone had not
// been given before, unless its plan is already on screen.
export function lineToAnnounce(
  page: HappeningPage,
  previousSequence: string,
  openEventIDs: ReadonlySet<string>,
): HappeningLine | null {
  return (
    page.happenings.find(
      (line) =>
        !line.read &&
        BigInt(line.sequence) > BigInt(previousSequence) &&
        !openEventIDs.has(line.event.id),
    ) ?? null
  );
}

// The chat to announce: the newest message from someone else that the phone had not been
// given before. knownSequences holds each chat's newest message from the previous fetch.
export function chatToAnnounce(
  page: ChatsPage,
  knownSequences: ReadonlyMap<string, string>,
  openEventIDs: ReadonlySet<string>,
): { chat: Chat; message: ChatMessage } | null {
  for (const chat of page.chats) {
    const message = chat.last_message;
    if (!message || message.from_you || chat.unread_count === 0) continue;
    if (openEventIDs.has(chat.event.id)) continue;
    if (
      BigInt(message.sequence) >
      BigInt(knownSequences.get(chat.event.id) ?? "0")
    )
      return { chat, message };
  }
  return null;
}

// One banner at a time: whichever happened last.
export function newestNotice(
  line: HappeningLine | null,
  found: { chat: Chat; message: ChatMessage } | null,
): Notice | null {
  const isMessage =
    found &&
    (!line ||
      new Date(found.message.created_at).getTime() >
        new Date(line.created_at).getTime());
  if (isMessage) return { type: "message", ...found };
  return line && { type: "update", line };
}

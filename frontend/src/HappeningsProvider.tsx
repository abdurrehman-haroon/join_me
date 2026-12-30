import { uuid } from "expo-modules-core";
import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type ReactNode,
} from "react";
import { useActivities } from "./ActivitiesProvider";
import {
  chatToAnnounce,
  lineToAnnounce,
  newestNotice,
  noticeID,
  type ChatsPage,
  type HappeningLine,
  type HappeningPage,
  type Notice,
} from "./happenings";
import { useRealtimeTarget } from "./RealtimeProvider";

const apiURL = process.env.EXPO_PUBLIC_API_URL ?? "http://localhost:8080";
const bannerFor = 6000;

type Happenings = {
  page: HappeningPage | null;
  chats: ChatsPage | null;
  // When the page arrived, for "3m" ages.
  loadedAt: number;
  error: string;
  banner: Notice | null;
  reload: () => void;
  markSeen: (sequence: string) => void;
  markAllRead: (sequence: string) => void;
  // Saves the newest message seen in a chat, and refreshes the list behind it.
  markChatRead: (eventID: string, sequence: string) => void;
  // Records the tap, marks an update read and returns the tap's interaction, which the
  // plan or chat it opens points back to. A chat is read once its messages have loaded.
  open: (notice: Notice, via: "banner" | "list") => string;
  dismissBanner: (how: "timed_out" | "swiped") => void;
  // While held, no banner shows: for one plan, or for every plan.
  holdBanners: (eventID: string | "all") => () => void;
  // The screens that can draw the banner, in the order they opened. Only the last does:
  // an iOS sheet leaves a strip of the screen behind it in view.
  bannerHosts: symbol[];
  addBannerHost: (host: symbol) => () => void;
};
const HappeningsContext = createContext<Happenings | null>(null);

async function getJSON<T>(path: string, signal: AbortSignal): Promise<T> {
  const response = await fetch(`${apiURL}${path}`, { signal });
  if (!response.ok) throw new Error(`HTTP ${response.status}`);
  return response.json();
}

// Keeps the newest updates and the chats for the whole app: the red count, the banner and
// both lists read from here. A live nudge or a reconnection fetches them again.
export function HappeningsProvider({ children }: { children: ReactNode }) {
  const { queue, sessionID } = useActivities();
  const [userID, setUserID] = useState<string | null>(null);
  const [page, setPage] = useState<HappeningPage | null>(null);
  const [chats, setChats] = useState<ChatsPage | null>(null);
  const [loadedAt, setLoadedAt] = useState(0);
  const [error, setError] = useState("");
  const [banner, setBanner] = useState<Notice | null>(null);
  const [bannerHosts, setBannerHosts] = useState<symbol[]>([]);
  const addBannerHost = useCallback((host: symbol) => {
    setBannerHosts((hosts) => [...hosts, host]);
    return () =>
      setBannerHosts((hosts) => hosts.filter((other) => other !== host));
  }, []);
  const held = useRef(new Map<symbol, string>());
  const knownSequence = useRef<string | null>(null);
  const knownMessages = useRef(new Map<string, string>());
  const fetching = useRef(false);
  // A nudge that lands during a fetch asks for one more.
  const waiting = useRef<"quietly" | "announcing" | null>(null);

  const record = useCallback(
    (
      action: "notification_opened" | "notification_banner_dismissed",
      notice: Notice,
      details: Record<string, unknown>,
    ) => {
      const interactionID = uuid.v4();
      queue.record({
        id: uuid.v4(),
        action,
        session_id: sessionID,
        interaction_id: interactionID,
        interaction_step: 1,
        // A message has no happening, so its plan is the target and details say which.
        ...(notice.type === "update"
          ? { trackable_type: "happening", trackable_id: notice.line.id }
          : { trackable_type: "event", trackable_id: notice.chat.event.id }),
        source: "happenings",
        occurred_at: new Date().toISOString(),
        details: {
          ...(notice.type === "update"
            ? { kind: notice.line.kind }
            : { kind: "message", message_id: notice.message.id }),
          ...details,
        },
      });
      return interactionID;
    },
    [queue, sessionID],
  );

  // The current banner, readable from callbacks that outlive a render.
  const shownBanner = useRef<Notice | null>(null);
  const showBanner = useCallback((notice: Notice | null) => {
    shownBanner.current = notice;
    setBanner(notice);
  }, []);
  const dismissBanner = useCallback(
    (how: "timed_out" | "swiped") => {
      if (!shownBanner.current) return;
      record("notification_banner_dismissed", shownBanner.current, { how });
      showBanner(null);
    },
    [record, showBanner],
  );
  useEffect(() => {
    if (!banner) return;
    const timer = setTimeout(() => dismissBanner("timed_out"), bannerFor);
    return () => clearTimeout(timer);
  }, [banner, dismissBanner]);

  const load = useCallback(
    async (announce: boolean) => {
      if (fetching.current) {
        if (announce) waiting.current = "announcing";
        else waiting.current ??= "quietly";
        return;
      }
      fetching.current = true;
      let again: typeof waiting.current = announce ? "announcing" : "quietly";
      while (again) {
        const announcing: boolean = again === "announcing";
        waiting.current = null;
        const controller = new AbortController();
        const timeout = setTimeout(() => controller.abort(), 12000);
        try {
          const [fresh, freshChats] = await Promise.all([
            getJSON<HappeningPage>("/me/happenings", controller.signal),
            getJSON<ChatsPage>("/me/chats", controller.signal),
          ]);
          const onScreen = new Set(held.current.values());
          const notice =
            announcing && knownSequence.current !== null && !onScreen.has("all")
              ? newestNotice(
                  lineToAnnounce(fresh, knownSequence.current, onScreen),
                  chatToAnnounce(freshChats, knownMessages.current, onScreen),
                )
              : null;
          knownSequence.current = fresh.sequence;
          knownMessages.current = new Map(
            freshChats.chats.map((chat) => [
              chat.event.id,
              chat.last_message?.sequence ?? "0",
            ]),
          );
          setPage(fresh);
          setChats(freshChats);
          setLoadedAt(Date.now());
          setError("");
          if (notice) {
            if (shownBanner.current)
              record("notification_banner_dismissed", shownBanner.current, {
                how: "replaced",
              });
            showBanner(notice);
          }
        } catch {
          setError("Could not load your happenings.");
        } finally {
          clearTimeout(timeout);
        }
        again = waiting.current;
      }
      fetching.current = false;
    },
    [record, showBanner],
  );

  // The live target is this person's own ID, so find out who they are first.
  useEffect(() => {
    if (userID) return;
    let retry: ReturnType<typeof setTimeout> | undefined;
    let active = true;
    const identify = async () => {
      try {
        const response = await fetch(`${apiURL}/me`);
        if (!response.ok) throw new Error(`HTTP ${response.status}`);
        const me: { id: string } = await response.json();
        if (active) setUserID(me.id);
      } catch {
        if (!active) return;
        setError("Could not load your happenings.");
        retry = setTimeout(() => void identify(), 5000);
      }
    };
    void identify();
    return () => {
      active = false;
      clearTimeout(retry);
    };
  }, [userID]);
  const { remember } = useRealtimeTarget("user_happenings", userID, {
    // Connected, or back from the background: catch up without announcing old news.
    ready: () => void load(false),
    update: () => void load(true),
    error: () => {},
  });
  useEffect(() => {
    if (page) remember(page.sequence);
  }, [page, remember]);

  const save = useCallback(
    async (path: string, body: Record<string, unknown>) => {
      try {
        const response = await fetch(`${apiURL}${path}`, {
          method: "PUT",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(body),
        });
        if (response.ok) void load(true);
      } catch {
        // Still unread on the server, so the next page shows it that way.
      }
    },
    [load],
  );

  const value = useMemo<Happenings>(() => {
    const markRead = (line: HappeningLine) => {
      if (line.read) return;
      setPage(
        (current) =>
          current && {
            ...current,
            happenings: current.happenings.map((existing) =>
              existing.id === line.id ? { ...existing, read: true } : existing,
            ),
          },
      );
      void save("/me/happenings/read", { ids: line.ids });
    };
    return {
      page,
      chats,
      loadedAt,
      error,
      banner,
      reload: () => void load(true),
      markSeen: (sequence) =>
        void save("/me/happenings/seen", { sequence }),
      markAllRead: (sequence) =>
        void save("/me/happenings/read", { all_through: sequence }),
      markChatRead: (eventID, sequence) =>
        void save(`/events/${eventID}/chat-read`, { sequence }),
      open: (notice, via) => {
        if (
          shownBanner.current &&
          noticeID(shownBanner.current) === noticeID(notice)
        )
          showBanner(null);
        const { count, at } =
          notice.type === "update"
            ? { count: notice.line.ids.length, at: notice.line.created_at }
            : {
                count: Math.max(1, notice.chat.unread_count),
                at: notice.message.created_at,
              };
        if (notice.type === "update") markRead(notice.line);
        return record("notification_opened", notice, {
          via,
          item_count: count,
          age_ms: Math.max(0, Date.now() - new Date(at).getTime()),
        });
      },
      dismissBanner,
      bannerHosts,
      addBannerHost,
      holdBanners: (eventID) => {
        const key = Symbol(eventID);
        held.current.set(key, eventID);
        return () => {
          held.current.delete(key);
        };
      },
    };
  }, [
    page,
    chats,
    loadedAt,
    error,
    banner,
    load,
    save,
    record,
    showBanner,
    dismissBanner,
    bannerHosts,
    addBannerHost,
  ]);
  return (
    <HappeningsContext.Provider value={value}>
      {children}
    </HappeningsContext.Provider>
  );
}

export function useHappenings() {
  const happenings = useContext(HappeningsContext);
  if (!happenings) throw new Error("HappeningsProvider missing");
  return happenings;
}

// No banners about a plan while it is on screen, or about anything on screens that
// should not be interrupted.
export function useHoldBanners(eventID: string | "all" | null) {
  const { holdBanners } = useHappenings();
  const hold = useRef(holdBanners);
  useEffect(() => {
    if (eventID) return hold.current(eventID);
  }, [eventID]);
}

import { useEffect, useState } from "react";
import {
  AccessibilityInfo,
  Animated,
  PanResponder,
  Pressable,
  StyleSheet,
  Text,
} from "react-native";
import { explore as theme, formatStart } from "./ExploreCards";
import {
  headline,
  messagePreview,
  noticeEvent,
  noticeID,
  noticeTarget,
  tipFor,
  type HappeningTarget,
  type Notice,
} from "./happenings";
import { useHappenings } from "./HappeningsProvider";

// The live banner. Screens that open over the app (modals) cover the one behind them, so
// each of those has its own, and whichever opened last shows it.
export default function HappeningBanner({
  onOpen,
}: {
  onOpen: (target: HappeningTarget) => void;
}) {
  const { banner, open, dismissBanner, bannerHosts, addBannerHost } =
    useHappenings();
  const [host] = useState(() => Symbol("banner"));
  useEffect(() => addBannerHost(host), [addBannerHost, host]);
  if (!banner || bannerHosts[bannerHosts.length - 1] !== host) return null;
  return (
    <Banner
      key={noticeID(banner)}
      notice={banner}
      onPress={() =>
        onOpen({
          type: noticeTarget(banner),
          event: noticeEvent(banner),
          referrer: open(banner, "banner"),
        })
      }
      onSwipe={() => dismissBanner("swiped")}
    />
  );
}

function Banner({
  notice,
  onPress,
  onSwipe,
}: {
  notice: Notice;
  onPress: () => void;
  onSwipe: () => void;
}) {
  const event = noticeEvent(notice);
  const [now] = useState(() => Date.now());
  const tip = notice.type === "update" ? tipFor(notice.line, now) : null;
  const [drop] = useState(() => new Animated.Value(-160));
  // A push up sends it away; a smaller one springs back.
  const [swipe] = useState(() =>
    PanResponder.create({
      onMoveShouldSetPanResponder: (_, gesture) => gesture.dy < -6,
      onPanResponderMove: (_, gesture) =>
        drop.setValue(Math.min(0, gesture.dy)),
      onPanResponderRelease: (_, gesture) => {
        if (gesture.dy < -24) onSwipe();
        else
          Animated.spring(drop, { toValue: 0, useNativeDriver: true }).start();
      },
      onPanResponderTerminate: () => drop.setValue(0),
    }),
  );
  useEffect(() => {
    void AccessibilityInfo.isReduceMotionEnabled().then((reduce) => {
      if (reduce) drop.setValue(0);
      else
        Animated.spring(drop, {
          toValue: 0,
          friction: 9,
          useNativeDriver: true,
        }).start();
    });
  }, [drop]);
  return (
    <Animated.View
      {...swipe.panHandlers}
      // Inside a sheet iOS takes any drag for the sheet itself, before the swipe is seen.
      onTouchCancel={onSwipe}
      style={[styles.place, { transform: [{ translateY: drop }] }]}
    >
      <Pressable
        accessibilityRole="button"
        accessibilityLiveRegion="polite"
        onPress={onPress}
        style={styles.card}
      >
        <Text style={styles.headline} numberOfLines={2}>
          {notice.type === "message"
            ? messagePreview(notice.message)
            : headline(notice.line, formatStart, now)}
        </Text>
        <Text style={styles.plan} numberOfLines={1}>
          {event.title} · {event.place_name}
        </Text>
        {tip && <Text style={styles.plan}>{tip}</Text>}
      </Pressable>
    </Animated.View>
  );
}

const styles = StyleSheet.create({
  place: { position: "absolute", top: 56, left: 16, right: 16, zIndex: 20 },
  card: {
    backgroundColor: theme.ink,
    borderRadius: 20,
    paddingHorizontal: 20,
    paddingVertical: 14,
    gap: 3,
    borderLeftWidth: 6,
    borderLeftColor: theme.red,
    shadowColor: "#203E30",
    shadowOpacity: 0.3,
    shadowRadius: 12,
    shadowOffset: { width: 0, height: 6 },
    elevation: 10,
  },
  headline: { fontFamily: theme.bodyBold, fontSize: 16, color: theme.cream },
  plan: { fontFamily: theme.body, fontSize: 13, color: theme.line },
});

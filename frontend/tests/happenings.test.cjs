const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const ts = require("typescript");

const loaded = {};
new Function(
  "exports",
  ts.transpileModule(fs.readFileSync("src/happenings.ts", "utf8"), {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2020,
    },
  }).outputText,
)(loaded);
const {
  headline,
  timeAgo,
  timeLeft,
  tipFor,
  lineToAnnounce,
  chatToAnnounce,
  messagePreview,
  newestNotice,
  noticeTarget,
} = loaded;

function line(kind, names = [], extra = {}) {
  return {
    id: `${kind}-${extra.sequence ?? 1}`,
    sequence: "1",
    kind,
    read: false,
    starts_at_before: null,
    starts_at_after: null,
    people: names.map((name) => ({ id: name, display_name: name })),
    ...extra,
    event: { id: "chai", is_host: false, ...extra.event },
  };
}

test("lines name up to two people, then count the rest", () => {
  const say = (names) => headline(line("joined", names), String, 0);
  assert.equal(say(["Ali"]), "Ali joined");
  assert.equal(say(["Hamza", "Ali"]), "Hamza and Ali joined");
  assert.equal(say(["Zara", "Hamza", "Ali"]), "Zara and 2 others joined");
  // Joined, left and joined again is still one person.
  assert.equal(say(["Ali", "Ali"]), "Ali joined");
});

test("full reads differently for the host, and a change shows both times", () => {
  const forHost = line("full", [], { event: { is_host: true } });
  assert.equal(headline(forHost, String, 0), "Your plan is full");
  assert.match(headline(line("full"), String, 0), /It's happening/);
  const changed = line("changed", [], {
    starts_at_before: "5pm",
    starts_at_after: "6pm",
  });
  assert.equal(headline(changed, String, 0), "New time: 6pm (was 5pm)");
});

test("ages", () => {
  const now = Date.parse("2026-12-29T12:00:00Z");
  assert.equal(timeAgo("2026-12-29T11:59:40Z", now), "now");
  assert.equal(timeAgo("2026-12-29T12:00:09Z", now), "now");
  assert.equal(timeAgo("2026-12-29T11:57:00Z", now), "3m");
  assert.equal(timeAgo("2026-12-29T07:00:00Z", now), "5h");
  assert.equal(timeAgo("2026-12-26T11:00:00Z", now), "3d");
});

test("the banner takes the newest unread line that is new to the phone", () => {
  const page = {
    happenings: [
      line("full", [], { sequence: "10" }),
      line("joined", ["Ali"], { sequence: "9" }),
    ],
  };
  const none = new Set();
  // Sequences compare as numbers: "9" is not newer than "10".
  assert.equal(lineToAnnounce(page, "8", none).kind, "full");
  assert.equal(lineToAnnounce(page, "10", none), null);
  assert.equal(lineToAnnounce(page, "8", new Set(["chai"])), null);
  page.happenings[0].read = true;
  assert.equal(lineToAnnounce(page, "8", none).kind, "joined");
});

function chat(eventID, sequence, extra = {}) {
  return {
    event: { id: eventID },
    unread_count: 1,
    last_message: {
      id: `${eventID}-${sequence}`,
      body: "See you",
      sequence,
      created_at: "2026-12-30T12:00:00Z",
      sender_name: "Sara",
      from_you: false,
      from_host: false,
      ...extra,
    },
  };
}

test("chat previews say who wrote and mark the host", () => {
  const say = (extra) => messagePreview(chat("chai", "1", extra).last_message);
  assert.equal(say({}), "Sara: See you");
  assert.equal(say({ from_host: true }), "Sara (host): See you");
  assert.equal(say({ from_you: true, from_host: true }), "You: See you");
  assert.equal(say({ body: "one\n\ntwo" }), "Sara: one two");
});

test("a message banner needs a new, unread message from someone else", () => {
  const none = new Set();
  const page = { chats: [chat("chai", "10"), chat("cricket", "3")] };
  const found = (known, open = none) =>
    chatToAnnounce(page, new Map(Object.entries(known)), open)?.message.id;
  assert.equal(found({ chai: "9", cricket: "3" }), "chai-10");
  assert.equal(found({ chai: "10", cricket: "3" }), undefined);
  // A chat's first message, or a plan joined since the last fetch.
  assert.equal(found({ chai: "10" }), "cricket-3");
  assert.equal(found({ cricket: "3" }, new Set(["chai"])), undefined);
  page.chats[0].unread_count = 0;
  assert.equal(found({ cricket: "3" }), undefined);
  page.chats[0] = chat("chai", "10", { from_you: true });
  assert.equal(found({ cricket: "3" }), undefined);
});

test("one banner at a time: whichever happened last", () => {
  const joined = line("joined", ["Ali"], { created_at: "2026-12-30T12:00:01Z" });
  const { event, last_message: message } = chat("chai", "1");
  const found = { chat: { event }, message };
  assert.equal(newestNotice(joined, found).type, "update");
  joined.created_at = "2026-12-30T11:59:59Z";
  assert.equal(newestNotice(joined, found).type, "message");
  assert.equal(newestNotice(joined, null).type, "update");
  assert.equal(newestNotice(null, found).type, "message");
  assert.equal(newestNotice(null, null), null);
});

test("reminders count down from the real time left", () => {
  const starts = "2026-12-30T18:00:00Z";
  const before = (minutes) => Date.parse(starts) - minutes * 60000;
  const left = (minutes) => timeLeft(starts, before(minutes));
  // Sent a few seconds after the tick, it still says the whole step.
  assert.equal(left(179.9), "3 hours");
  assert.equal(left(90), "1½ hours");
  assert.equal(left(60), "1 hour");
  assert.equal(left(45), "45 minutes");
  assert.equal(left(1), "1 minute");
  assert.equal(left(24 * 60), "24 hours");
  assert.equal(left(84 * 60), "3½ days");
  assert.equal(left(0), null);

  const event = { starts_at: starts };
  const alone = line("nobody_in", [], { tip: "family", event });
  const say = (kind, minutes) =>
    headline({ ...alone, kind }, String, before(minutes));
  assert.equal(say("nobody_in", 180), "Nobody's in yet · starts in 3 hours");
  assert.equal(say("starts_soon", 60), "Starts in 1 hour");
  assert.equal(say("nobody_in", -5), "Nobody joined");
  assert.equal(say("starts_soon", -5), "Started");
  assert.match(tipFor(alone, before(60)), /cousin/);
  assert.equal(tipFor(alone, before(-5)), null);
  assert.equal(tipFor({ ...alone, tip: "new_one" }, before(60)), null);
  assert.equal(tipFor({ ...alone, kind: "starts_soon" }, before(60)), null);
});

test("doing it again: the host is asked, last time's people hear who is hosting", () => {
  const event = {
    host_name: "Sara",
    starts_at: "Tue 6pm",
  };
  const ask = line("do_it_again", [], { event });
  const news = line("repeated", [], { event });
  assert.equal(headline(ask, String, 0), "That's a wrap. Do it again?");
  assert.equal(headline(news, String, 0), "Sara is doing this again · Tue 6pm");
  // The question opens the filled-in form; the news opens the new plan.
  assert.equal(noticeTarget({ type: "update", line: ask }), "repeat");
  assert.equal(noticeTarget({ type: "update", line: news }), "plan");
  assert.equal(noticeTarget({ type: "message" }), "chat");
});

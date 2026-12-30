const test = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const ts = require("typescript");

const loaded = {};
new Function(
  "exports",
  ts.transpileModule(fs.readFileSync("src/planTimes.ts", "utf8"), {
    compilerOptions: {
      module: ts.ModuleKind.CommonJS,
      target: ts.ScriptTarget.ES2020,
    },
  }).outputText,
)(loaded);
const { usualLengths, lengthLabel, parseHours, hoursText, minutesBetween, nextSameTime, isHappeningNow } =
  loaded;

test("lengths read and type as hours", () => {
  assert.deepEqual(usualLengths.map(lengthLabel), ["1h", "1½h", "2h", "3h"]);
  for (const [typed, minutes] of [
    ["4", 240],
    [" 2.5 ", 150],
    ["2,5", 150],
    ["0.25", 15],
    ["24", 1440],
    ["24.5", null],
    ["0", null],
    ["", null],
    ["-1", null],
    ["2h", null],
    ["1e1", null],
  ])
    assert.equal(parseHours(typed), minutes, typed);
  // An edited plan shows its length back the way it was typed.
  for (const minutes of [15, 150, 240, 270, 1440])
    assert.equal(parseHours(hoursText(minutes)), minutes);
  assert.equal(
    minutesBetween("2026-12-31T22:00:00Z", "2027-01-01T01:30:00Z"),
    210,
  );
});

test("a plan is happening from its start until its end, unless it is off", () => {
  const plan = {
    starts_at: "2026-12-31T18:00:00Z",
    ends_at: "2026-12-31T20:00:00Z",
    status: { slug: "scheduled" },
  };
  const at = (clock) => Date.parse(`2026-12-31T${clock}:00Z`);
  assert.equal(isHappeningNow(plan, at("17:59")), false);
  assert.equal(isHappeningNow(plan, at("18:00")), true);
  assert.equal(isHappeningNow(plan, at("19:59")), true);
  assert.equal(isHappeningNow(plan, at("20:00")), false);
  const off = { ...plan, status: { slug: "cancelled" } };
  assert.equal(isHappeningNow(off, at("19:00")), false);
});

test("doing it again keeps the weekday and time, on the next one still ahead", () => {
  const friday = new Date(2027, 0, 1, 18, 30);
  const again = (now) => nextSameTime(friday.toISOString(), now.getTime());
  const same = (got, want) => assert.equal(got.getTime(), want.getTime());
  same(again(new Date(2027, 0, 2, 11)), new Date(2027, 0, 8, 18, 30));
  same(again(new Date(2027, 0, 8, 18, 29)), new Date(2027, 0, 8, 18, 30));
  same(again(new Date(2027, 0, 8, 18, 30)), new Date(2027, 0, 15, 18, 30));
  same(again(new Date(2027, 2, 1, 9)), new Date(2027, 2, 5, 18, 30));
  // Called off before its day.
  same(again(new Date(2026, 11, 30)), friday);
});

// How long a plan runs and how its times read. Pure, so it can be tested without a phone.

// The lengths offered as one tap, in minutes. Anything else is typed in hours.
export const usualLengths = [60, 90, 120, 180];
export const defaultLength = 120;
const longest = 24 * 60;

export function lengthLabel(minutes: number): string {
  return `${Math.floor(minutes / 60)}${minutes % 60 ? "½" : ""}h`;
}

// Hours as typed ("4", "2.5" or "2,5") to minutes; null when it is not a usable length.
export function parseHours(typed: string): number | null {
  const text = typed.trim().replace(",", ".");
  if (!/^\d{1,2}(\.\d{1,2})?$/.test(text)) return null;
  const minutes = Math.round(Number(text) * 60);
  return minutes > 0 && minutes <= longest ? minutes : null;
}

export function minutesBetween(startsAt: string, endsAt: string): number {
  return Math.round(
    (new Date(endsAt).getTime() - new Date(startsAt).getTime()) / 60000,
  );
}

// Minutes back to what someone would type: 270 is "4.5".
export function hoursText(minutes: number): string {
  return String(Number((minutes / 60).toFixed(2)));
}

// The same weekday and time, the next one still ahead. A plan called off before its day
// keeps its own time.
export function nextSameTime(startsAt: string, now: number): Date {
  const start = new Date(startsAt);
  while (start.getTime() <= now) start.setDate(start.getDate() + 7);
  return start;
}

export function formatClock(at: string | Date): string {
  return new Date(at).toLocaleTimeString([], {
    hour: "numeric",
    minute: "2-digit",
  });
}

export function isHappeningNow(
  plan: { starts_at: string; ends_at: string; status: { slug: string } },
  now: number,
): boolean {
  return (
    plan.status.slug === "scheduled" &&
    new Date(plan.starts_at).getTime() <= now &&
    now < new Date(plan.ends_at).getTime()
  );
}

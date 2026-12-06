# Join Me mobile app

Expo SDK 57 / React Native, with a native MapLibre map and OpenFreeMap Liberty tiles. `index.ts` registers `src/NativeApp.tsx`; `src/ExploreScreen.tsx` owns the connected Explore map. Only connected screens ship in the app: Explore and You, with a centred ＋ between them. You holds Your events and the profile behind a switch (`src/YouScreen.tsx`). The tab bar and EventForm use the Explore palette and fonts from `explore` in `src/ExploreCards.tsx`. The ＋ opens EventForm anywhere; without a place in view, `src/PlacePicker.tsx` opens over it: a map of every place from `GET /cities/lahore/places` (once per run), search through `GET /cities/lahore/places/search`, kind filters, a list of places in view or search results, a place card with its next events, and "Use this place". Location (`expo-location`, `src/location.ts`) is asked after looking around (`src/lookAround.ts`) or with ⌖, and is used only to order and measure, never stored. A place that is not listed can be pinned (`src/PinSheet.tsx`) and is created with the event. After posting, `src/Celebration.tsx` celebrates and lands on the event; `src/share.tsx` shares to WhatsApp or the share sheet with a `joinme://events/{id}` link, which the app opens (`app.json` scheme `joinme`).

## Run

Start the Go API and PostGIS database first (see `../backend/README.md`). With Xcode and an iOS simulator:

```sh
pnpm run ios
```

MapLibre requires a development build; Expo Go does not include its native module. After changing config plugins, run `pnpm exec expo prebuild --platform ios` before rebuilding. For later JavaScript updates, use `pnpm start`, then `i` to open the app or `r` to reload it.

On an Android phone (local build, no cloud): install JDK 17 and the Android SDK (`platform-tools`, `platforms;android-36`, `build-tools;36.0.0`, `ndk;27.1.12297006`), set `JAVA_HOME` and `ANDROID_HOME`, turn on USB debugging on the phone and connect it by cable. With the phone on the same Wi-Fi as the computer:

```sh
EXPO_PUBLIC_API_URL=http://<computer LAN IP>:8080 pnpm exec expo run:android --device
```

The first build creates the ignored `android/` folder and installs the development build; later JavaScript changes reload over Wi-Fi.

Configuration (Expo public environment variables, no secrets):

- `EXPO_PUBLIC_API_URL`: defaults to `http://localhost:8080` for the iOS simulator. On a physical phone, use your computer's reachable LAN address; production needs HTTPS.
- `EXPO_PUBLIC_MAP_STYLE_URL`: defaults to `https://tiles.openfreemap.org/styles/liberty`. A replacement style must include the Noto Sans Regular glyphs used by our labels, or adjust the label font with the style.

Restart Metro after changing environment values.

## Sign-in

Nothing is reachable signed out. `src/auth.tsx` keeps the session token in secure storage (Keychain/Keystore) and checks it with `/me` at launch, showing "Can’t reach Join Me" with Try again if the API is down. `src/api.ts` adds the token to every request, the WebSocket and long poll, and returns to sign-in on any 401. `src/SignInScreen.tsx` has the welcome card (Google, Apple, email sign-up, sign-in), sign-up with a password, a 6-digit code with one-time-code autofill and a 30-second resend timer, sign-in, and forgot/reset password. Behind it `src/WelcomeScene.tsx` flies the 3D map between six Lahore hangout places, each with a sample plan (drag to orbit); the card flips between steps and the floating cards follow the phone’s tilt. Reduce Motion turns the motion off. The rules are in `../docs/plan.md` "Sign-in".

In development, sign up with any email and read the code from the API log ("verify_email code for …").

Google and Apple are off until configured; `app.config.js` adds their native config only then, so rebuild the development build after changing these:

- `EXPO_PUBLIC_GOOGLE_WEB_CLIENT_ID` and `EXPO_PUBLIC_GOOGLE_IOS_CLIENT_ID`: OAuth client IDs from Google Cloud console (the API's `GOOGLE_CLIENT_IDS` must include the web one). Android also needs an Android OAuth client with the signing key's SHA-1.
- `EXPO_PUBLIC_APPLE_SIGN_IN=true`: adds the Sign in with Apple entitlement (iOS only). Expo applies expo-apple-authentication's plugin automatically, so without this setting `app.config.js` removes the entitlement again. The App ID needs the capability, which needs a paid Apple developer account; the API's `APPLE_CLIENT_IDS` must be the bundle ID.

## Connected map behavior

Explore loads Lahore's districts, places and upcoming events from the hierarchy API. The map follows the cards and takes no gestures of its own; selecting districts and events updates the camera and highlights. Each level (city, district, place) is its own feed page, side by side: a sideways swipe drags the next level in 1:1 and the level either side is kept built. Holding and dragging the rail's dots scrubs through districts or places. Loading, empty, failed-request and retry states are present. No location permission is requested. Map attribution remains enabled.

Places come from OpenStreetMap through a weekly backend job (`../backend/seeds/lahore_osm_places.sql`). Event browsing, creation from a place, joining/leaving and details are connected. Hostel Cup, fake settings and sample action sheets have been removed.

Checks: `pnpm exec expo lint index.ts src` and `pnpm exec tsc --noEmit`.

Explore shows the coming seven days through Lahore district and place cards. District feeds include up to 20 events per place. There is no place page in the app for now (removed 2026-11-04); the API still serves place views, which the district feed loads for the place card in view. Cancelled, completed and elapsed events are excluded from Explore but remain available by API ID and in Your events.

To create an event, scroll the district feed to a place and choose **+ Start something** on its card (available once that place's view has loaded). Enter title, type, YYYY-MM-DD date, 24-hour HH:mm start time, optional place spot and positive capacity including the host. Time uses the phone’s local zone and is sent as an ISO timestamp. The API makes the signed-in user the host. Submission blocks repeated taps, preserves values on errors and reuses its request receipt when confirming an uncertain result.

Event details show Join, Leave, Full, Joining closed, or host information using the API’s viewer flags for the signed-in user. Both actions block repeated taps, refresh roster/capacity and Explore after the request, and reconcile uncertain failures with the server. Hosts cannot leave; non-host leaves are allowed regardless of status/time. Your events, host editing/cancellation and host signup insights are connected.

Your events uses `GET /me/events?section=upcoming|past&offset=0` (50 events/page, nullable `next_offset`). Hosted and joined events are included independently of Explore. Past includes cancelled/completed/elapsed events. `PUT /events/{id}/cancellation` lets only the configured demo host cancel upcoming scheduled events; repeat cancellation succeeds. The roster is retained, and cancellation locks the same event row as participation. Native details reconcile after changes and refresh Your events/Explore. No notification delivery is added.

Participant event chat opens from event details after joining (hosts are participants). History loads 50 at a time; the shared WebSocket connection delivers updates and recovers gaps, with long polling when sockets are unavailable. Older messages retain scroll position; new messages offer a jump when reading history. Drafts and pending sends remain in memory when closing/reopening chat for the same mounted event; retries reuse the same UUID. Cancelled/completed events show read-only history. Push remains deferred.

## Basic profile

The You tab loads the signed-in user with GET /me and shows their email and Sign out. Edit name opens a single field with Save/Cancel; PATCH /me trims and validates 1–100 Unicode characters on one line, returns the saved profile and uses the existing automatic timestamps. Failed/uncertain saves retain the draft for retry; Cancel reloads the saved name. Personal activity, event goals, milestones and monthly recap are connected. No fake campus verification, account actions or notification settings are shown.

## Activity tracking

Event creation and loaded event-details-to-join use interaction IDs/steps and monotonic elapsed/foreground-visible timings. Backgrounds and overlays pause active time; reopening starts a new interaction. Reading/thinking counts as active. Process restarts do not restore old interactions.

ActivitiesProvider persists a bounded queue through Expo FileSystem (already included in the development build), scoped to API URL. It keeps up to 1,000 rows for seven days, sends batches of 25 while foregrounded, and retries unchanged IDs with bounded backoff. Actor identity is rechecked before delivery; old actors are never silently reassigned. App termination can lose the last unwritten activity. The queue never retries business mutations.

After an uncertain creation, fields are frozen and Confirm creation reuses the original request receipt/body. A definite rejection allows corrections. Closing the form does not persist its draft or request; check the event list before starting another attempt after uncertainty. See ../docs/activities.md. make check includes deterministic activity timing/queue tests.

Explore records city/district views once per session and event-detail views, with the district view's interaction as the event view's referrer. Since the place level was removed (2026-11-04), Explore records no `place_viewed`. The removed Map screen's sport-filter and empty-result actions remain only as historical database/report values and are rejected by client ingestion. See `../docs/activities.md`.

Chat activities start only after an authorized history load and visible modal, pause in background and close/reopen with fresh interaction IDs. Refreshes preserve the visit. Pending messages keep their original activity headers on Retry even after reopening; message contents stay out of activities. `pnpm run test:activities` covers chat lifecycle timing as well as earlier flows.

The root activity queue records one `session_started` per process visit, reusing the session UUID as activity ID. Effect replay and background/foreground do not create another start; relaunch starts a new session while saved deliveries retain their original IDs. No screen, entity or timing details are attached to startup.

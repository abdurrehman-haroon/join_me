import * as AppleAuthentication from "expo-apple-authentication";
import { DeviceMotion } from "expo-sensors";
import { LinearGradient } from "expo-linear-gradient";
import {
  GoogleSignin,
  isErrorWithCode,
  isSuccessResponse,
  statusCodes,
} from "@react-native-google-signin/google-signin";
import { useCallback, useEffect, useRef, useState } from "react";
import { Easing as SkyEasing, withTiming } from "react-native-reanimated";
import {
  AccessibilityInfo,
  ActivityIndicator,
  Animated,
  Easing,
  KeyboardAvoidingView,
  Platform,
  Pressable,
  ScrollView,
  StyleSheet,
  Text,
  TextInput,
  View,
} from "react-native";
import { apiURL } from "./api";
import { useAuth, type SignedInUser } from "./auth";
import { explore } from "./ExploreCards";
import { night } from "./night";
import StarryNightSky, { useSkyInputs } from "./StarryNightSky";
import WelcomeScene, { tourStops, type TourStop } from "./WelcomeScene";

// Signing up and in: the welcome card with Google, Apple and email; email sign-up with
// a password and an emailed 6-digit code; password sign-in; and password reset. The
// server owns every rule (see openapi.yaml /auth/*); this screen shows its messages.

type Step =
  | { name: "welcome" }
  | { name: "signup" }
  | { name: "login" }
  // The password typed at sign-up or sign-in goes with the code: verifying sets it.
  | { name: "verify"; email: string; password: string; notice: string }
  | { name: "forgot" }
  | { name: "reset"; email: string };

type SessionResponse = { token: string; is_new_user: boolean; user: SignedInUser };

// Google and Apple appear only when this build is configured for them (app.config.js).
const googleWebClientID = process.env.EXPO_PUBLIC_GOOGLE_WEB_CLIENT_ID;
const googleIOSClientID = process.env.EXPO_PUBLIC_GOOGLE_IOS_CLIENT_ID;
const googleConfigured = Boolean(
  googleWebClientID && (Platform.OS !== "ios" || googleIOSClientID),
);
if (googleConfigured)
  // The ID token's audience is the web client, which the API checks.
  GoogleSignin.configure({ webClientId: googleWebClientID, iosClientId: googleIOSClientID });
const appleConfigured = Platform.OS === "ios" && process.env.EXPO_PUBLIC_APPLE_SIGN_IN === "true";

// Seconds before another code can be requested; the API enforces the same wait.
const resendSeconds = 30;

// Calls a public /auth endpoint. Returns the response, or null if the server could not be reached.
async function postAuth(path: string, body: object): Promise<Response | null> {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 15000);
  try {
    return await fetch(`${apiURL}/auth/${path}`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(body),
      signal: controller.signal,
    });
  } catch {
    return null;
  } finally {
    clearTimeout(timeout);
  }
}

// The server's plain-text message, starting with a capital letter, for showing as is.
async function messageFrom(response: Response | null) {
  if (!response) return "Can’t reach Join Me. Check your connection and try again.";
  const text = (await response.text()).trim();
  if (!text) return "Something went wrong. Try again.";
  return text.charAt(0).toUpperCase() + text.slice(1) + (/[.!?]$/.test(text) ? "" : ".");
}

export default function SignInScreen() {
  const { signedIn } = useAuth();
  const [step, setStep] = useState<Step>({ name: "welcome" });
  const [reduceMotion, setReduceMotion] = useState(false);
  const [stop, setStop] = useState<TourStop>(tourStops[0]);
  const [appleAvailable, setAppleAvailable] = useState(false);

  // 0 when the card shows its step; 1 while it fades out to change step.
  const [change] = useState(() => new Animated.Value(0));
  const changing = useRef(false);
  // The floating cards show only with the welcome card; they fade rather than pop.
  const [tickets] = useState(() => new Animated.Value(1));
  // The phone's tilt, -1 to 1 on each axis, drives the parallax of the floating cards.
  const [tiltX] = useState(() => new Animated.Value(0));
  const [tiltY] = useState(() => new Animated.Value(0));
  // The brand rises in once; the welcome card follows.
  const [intro] = useState(() => new Animated.Value(0));
  // The floating event cards bob gently, out of step with each other.
  const [bob] = useState(() => new Animated.Value(0));
  // A star flares behind the logo's dot as the brand lands, then breathes.
  const [flare] = useState(() => new Animated.Value(0));
  const [breath] = useState(() => new Animated.Value(0));
  // The finger and the phone's tilt, read by the sky's shader.
  const sky = useSkyInputs();

  useEffect(() => {
    void AccessibilityInfo.isReduceMotionEnabled().then(setReduceMotion);
    const subscription = AccessibilityInfo.addEventListener("reduceMotionChanged", setReduceMotion);
    return () => subscription.remove();
  }, []);

  useEffect(() => {
    if (appleConfigured) void AppleAuthentication.isAvailableAsync().then(setAppleAvailable);
  }, []);

  useEffect(() => {
    if (reduceMotion) {
      intro.setValue(1);
      flare.setValue(1);
      return;
    }
    // The sky fades in first (StarryNightSky), so the brand waits a moment for it.
    Animated.timing(intro, {
      toValue: 1,
      duration: 1100,
      delay: 300,
      easing: Easing.out(Easing.exp),
      useNativeDriver: true,
    }).start();
    Animated.timing(flare, {
      toValue: 1,
      duration: 600,
      delay: 1000,
      easing: Easing.out(Easing.cubic),
      useNativeDriver: true,
    }).start();
    const breathing = Animated.loop(
      Animated.sequence([
        Animated.timing(breath, { toValue: 1, duration: 3000, easing: Easing.inOut(Easing.sin), useNativeDriver: true }),
        Animated.timing(breath, { toValue: 0, duration: 3000, easing: Easing.inOut(Easing.sin), useNativeDriver: true }),
      ]),
    );
    breathing.start();
    const bobbing = Animated.loop(
      Animated.sequence([
        Animated.timing(bob, { toValue: 1, duration: 2600, easing: Easing.inOut(Easing.sin), useNativeDriver: true }),
        Animated.timing(bob, { toValue: 0, duration: 2600, easing: Easing.inOut(Easing.sin), useNativeDriver: true }),
      ]),
    );
    bobbing.start();
    return () => {
      bobbing.stop();
      breathing.stop();
    };
  }, [reduceMotion, intro, bob, flare, breath]);

  // The tilt only moves the floating cards, which the welcome card alone shows.
  const welcome = step.name === "welcome";
  useEffect(() => {
    if (reduceMotion || !welcome) return;
    DeviceMotion.setUpdateInterval(50);
    const subscription = DeviceMotion.addListener(({ rotation }) => {
      if (!rotation) return;
      // Holding the phone upright is about 0.9 rad of pitch; lean from there.
      const x = Math.max(-1, Math.min(1, rotation.gamma / 0.5));
      const y = Math.max(-1, Math.min(1, (rotation.beta - 0.9) / 0.5));
      tiltX.setValue(x);
      tiltY.setValue(y);
      sky.tiltX.set(x);
      sky.tiltY.set(y);
    });
    return () => subscription.remove();
  }, [reduceMotion, welcome, tiltX, tiltY, sky]);

  useEffect(() => {
    Animated.timing(tickets, {
      toValue: welcome ? 1 : 0,
      duration: reduceMotion ? 0 : 220,
      easing: Easing.out(Easing.quad),
      useNativeDriver: true,
    }).start();
  }, [welcome, reduceMotion, tickets]);

  const onStop = useCallback((next: TourStop) => setStop(next), []);

  // The card fades and dips, changes step while it is invisible (so its new height
  // never shows mid-animation), then rises back in. Taps during a change are ignored.
  function goTo(next: Step) {
    if (reduceMotion) {
      setStep(next);
      return;
    }
    if (changing.current) return;
    changing.current = true;
    Animated.timing(change, { toValue: 1, duration: 140, easing: Easing.in(Easing.quad), useNativeDriver: true }).start(
      () => {
        setStep(next);
        Animated.timing(change, {
          toValue: 0,
          duration: 260,
          easing: Easing.out(Easing.cubic),
          useNativeDriver: true,
        }).start(() => {
          changing.current = false;
        });
      },
    );
  }

  async function finishSignIn(response: Response) {
    const session: SessionResponse = await response.json();
    await signedIn(session.token, session.user);
  }

  const parallax = (depth: number) => ({
    transform: [
      { perspective: 900 },
      { translateX: tiltX.interpolate({ inputRange: [-1, 1], outputRange: [-14 * depth, 14 * depth] }) },
      { translateY: tiltY.interpolate({ inputRange: [-1, 1], outputRange: [-10 * depth, 10 * depth] }) },
      { rotateY: tiltX.interpolate({ inputRange: [-1, 1], outputRange: ["-14deg", "14deg"] }) },
      { rotateX: tiltY.interpolate({ inputRange: [-1, 1], outputRange: ["10deg", "-10deg"] }) },
    ],
  });

  // A finger on the city also stirs the sky above it; the swirl settles when it lifts.
  function stirSky(x: number, y: number) {
    if (reduceMotion || !welcome) return;
    sky.touchX.set(x);
    sky.touchY.set(y);
    sky.touchAmount.set(withTiming(1, { duration: 160, easing: SkyEasing.out(SkyEasing.quad) }));
  }
  function settleSky() {
    sky.touchAmount.set(withTiming(0, { duration: 1200, easing: SkyEasing.out(SkyEasing.cubic) }));
  }

  return (
    <View style={styles.root}>
      <View
        style={StyleSheet.absoluteFill}
        onTouchStart={({ nativeEvent }) => stirSky(nativeEvent.pageX, nativeEvent.pageY)}
        onTouchMove={({ nativeEvent }) => stirSky(nativeEvent.pageX, nativeEvent.pageY)}
        onTouchEnd={settleSky}
        onTouchCancel={settleSky}
      >
        <WelcomeScene reduceMotion={reduceMotion} touring={welcome} onStop={onStop} />
      </View>
      <StarryNightSky inputs={sky} moving={welcome} reduceMotion={reduceMotion} />
      {/* Fades the map into the night behind the card. */}
      <LinearGradient
        pointerEvents="none"
        colors={["#0A143300", "#0A143300", "#0A1433F2"]}
        locations={[0, 0.5, 0.8]}
        style={StyleSheet.absoluteFill}
      />

      <Animated.View
        pointerEvents="none"
        style={[
          styles.brand,
          {
            opacity: intro,
            transform: [{ translateY: intro.interpolate({ inputRange: [0, 1], outputRange: [40, 0] }) }],
          },
        ]}
      >
        {/* One heading for screen readers; the dot and its star are decoration. */}
        <View style={styles.logoRow} accessible accessibilityRole="header" accessibilityLabel="join me">
          <Text style={styles.logo}>join me</Text>
          <View importantForAccessibility="no-hide-descendants">
            <Animated.View
              style={[
                styles.dotStar,
                {
                  opacity: Animated.multiply(flare, breath.interpolate({ inputRange: [0, 1], outputRange: [0.75, 1] })),
                  transform: [
                    { scale: flare.interpolate({ inputRange: [0, 1], outputRange: [0.3, 1] }) },
                    { scale: breath.interpolate({ inputRange: [0, 1], outputRange: [0.96, 1.04] }) },
                  ],
                },
              ]}
            />
            <Text style={[styles.logo, styles.logoDot]}>.</Text>
          </View>
        </View>
        <Text style={styles.tagline}>Drop a pin. Find company.</Text>
      </Animated.View>

      <Animated.View style={[styles.floating, { opacity: tickets }]} pointerEvents="none">
          <Animated.View
            style={[
              styles.ticket,
              styles.ticketLeft,
              parallax(1.4),
              { opacity: intro },
            ]}
          >
            <Animated.View
              style={{ transform: [{ translateY: bob.interpolate({ inputRange: [0, 1], outputRange: [0, -8] }) }] }}
            >
              <Text style={styles.ticketKicker}>JOIN ME FOR</Text>
              <Text style={styles.ticketTitle} numberOfLines={1}>
                {stop.plan}
              </Text>
              <Text style={styles.ticketMeta} numberOfLines={1}>
                📍 {stop.name}
              </Text>
            </Animated.View>
          </Animated.View>
          <Animated.View style={[styles.ticket, styles.ticketRight, parallax(2.2), { opacity: intro }]}>
            <Animated.View
              style={{ transform: [{ translateY: bob.interpolate({ inputRange: [0, 1], outputRange: [-6, 4] }) }] }}
            >
              <Text style={styles.ticketKicker}>ANYTHING GOES</Text>
              <Text style={styles.ticketTitle}>You + whoever’s in</Text>
              <Text style={styles.ticketMeta}>Drag the city to look around</Text>
            </Animated.View>
          </Animated.View>
      </Animated.View>

      <KeyboardAvoidingView
        behavior={Platform.OS === "ios" ? "padding" : undefined}
        style={styles.sheetArea}
        pointerEvents="box-none"
      >
        <Animated.View
          style={[
            styles.card,
            {
              opacity: Animated.multiply(intro, change.interpolate({ inputRange: [0, 1], outputRange: [1, 0] })),
              transform: [
                { translateY: intro.interpolate({ inputRange: [0, 1], outputRange: [80, 0] }) },
                { translateY: change.interpolate({ inputRange: [0, 1], outputRange: [0, 18] }) },
                { scale: change.interpolate({ inputRange: [0, 1], outputRange: [1, 0.97] }) },
              ],
            },
          ]}
        >
          {/* Scrolls when the keyboard leaves too little room for the whole card. */}
          <ScrollView
            bounces={false}
            keyboardShouldPersistTaps="handled"
            showsVerticalScrollIndicator={false}
          >
          {step.name === "welcome" && (
            <WelcomeCard
              google={googleConfigured}
              apple={appleConfigured && appleAvailable}
              onSignUp={() => goTo({ name: "signup" })}
              onLogin={() => goTo({ name: "login" })}
              onSession={finishSignIn}
            />
          )}
          {step.name === "signup" && (
            <SignUpForm
              onBack={() => goTo({ name: "welcome" })}
              onLogin={() => goTo({ name: "login" })}
              onCodeSent={(email, password) =>
                goTo({ name: "verify", email, password, notice: `We sent a 6-digit code to ${email}.` })
              }
            />
          )}
          {step.name === "login" && (
            <LoginForm
              onBack={() => goTo({ name: "welcome" })}
              onForgot={() => goTo({ name: "forgot" })}
              onSession={finishSignIn}
              onNeedsVerification={(email, password) =>
                goTo({
                  name: "verify",
                  email,
                  password,
                  notice: `Verify your email first. We sent a code to ${email}.`,
                })
              }
            />
          )}
          {step.name === "verify" && (
            <CodeForm
              key={step.email}
              title="Check your email"
              notice={step.notice}
              email={step.email}
              onBack={() => goTo({ name: "signup" })}
              onResend={() => postAuth("verify-email/code", { email: step.email })}
              onSubmit={(code) => postAuth("verify-email", { email: step.email, code, password: step.password })}
              onSession={finishSignIn}
            />
          )}
          {step.name === "forgot" && (
            <ForgotForm
              onBack={() => goTo({ name: "login" })}
              onCodeSent={(email) => goTo({ name: "reset", email })}
            />
          )}
          {step.name === "reset" && (
            <ResetForm email={step.email} onBack={() => goTo({ name: "forgot" })} onSession={finishSignIn} />
          )}
          </ScrollView>
        </Animated.View>
      </KeyboardAvoidingView>
    </View>
  );
}

function WelcomeCard({
  google,
  apple,
  onSignUp,
  onLogin,
  onSession,
}: {
  google: boolean;
  apple: boolean;
  onSignUp: () => void;
  onLogin: () => void;
  onSession: (response: Response) => Promise<void>;
}) {
  const [busy, setBusy] = useState<"google" | "apple" | null>(null);
  const [error, setError] = useState("");

  async function continueWithGoogle() {
    setBusy("google");
    setError("");
    try {
      await GoogleSignin.hasPlayServices();
      const result = await GoogleSignin.signIn();
      if (!isSuccessResponse(result)) return; // cancelled
      if (!result.data.idToken) throw new Error("Google returned no ID token");
      const response = await postAuth("google", { id_token: result.data.idToken });
      if (response?.ok) await onSession(response);
      else setError(await messageFrom(response));
    } catch (problem) {
      if (isErrorWithCode(problem) && problem.code === statusCodes.IN_PROGRESS) return;
      setError("Google sign-in didn’t work. Try again or use your email.");
    } finally {
      setBusy(null);
    }
  }

  async function continueWithApple() {
    setBusy("apple");
    setError("");
    try {
      const credential = await AppleAuthentication.signInAsync({
        requestedScopes: [
          AppleAuthentication.AppleAuthenticationScope.FULL_NAME,
          AppleAuthentication.AppleAuthenticationScope.EMAIL,
        ],
      });
      // Apple shares the name only the first time someone signs in to this app.
      const name = [credential.fullName?.givenName, credential.fullName?.familyName]
        .filter(Boolean)
        .join(" ");
      const response = await postAuth("apple", {
        identity_token: credential.identityToken,
        display_name: name,
      });
      if (response?.ok) await onSession(response);
      else setError(await messageFrom(response));
    } catch (problem) {
      if ((problem as { code?: string }).code === "ERR_REQUEST_CANCELED") return;
      setError("Apple sign-in didn’t work. Try again or use your email.");
    } finally {
      setBusy(null);
    }
  }

  return (
    <View style={styles.cardBody}>
      <Text style={styles.kicker}>COFFEE · MOVIES · MATCHES · ANYTHING</Text>
      <Text style={styles.title}>Never go alone.</Text>
      <Text style={styles.body}>
        Heading out? Drop a pin, say “join me”, and see who’s up for it. Or join someone else’s plan.
      </Text>
      {google && (
        <Pressable
          accessibilityRole="button"
          disabled={busy !== null}
          onPress={() => void continueWithGoogle()}
          style={({ pressed }) => [styles.socialButton, styles.googleButton, pressed && styles.pressed]}
        >
          {busy === "google" ? (
            <ActivityIndicator color="#1F1F1F" />
          ) : (
            <>
              <Text style={styles.googleMark}>
                <Text style={{ color: "#4285F4" }}>G</Text>
              </Text>
              <Text style={styles.googleText}>Continue with Google</Text>
            </>
          )}
        </Pressable>
      )}
      {apple && (
        <AppleAuthentication.AppleAuthenticationButton
          buttonType={AppleAuthentication.AppleAuthenticationButtonType.CONTINUE}
          buttonStyle={AppleAuthentication.AppleAuthenticationButtonStyle.WHITE}
          cornerRadius={14}
          style={styles.appleButton}
          onPress={() => void continueWithApple()}
        />
      )}
      <Pressable
        accessibilityRole="button"
        disabled={busy !== null}
        onPress={onSignUp}
        style={({ pressed }) => [styles.primary, pressed && styles.pressed]}
      >
        <Text style={styles.primaryText}>Sign up with email</Text>
        <Text style={styles.primaryText}>→</Text>
      </Pressable>
      <Pressable accessibilityRole="button" onPress={onLogin} style={styles.linkRow}>
        <Text style={styles.linkMuted}>
          Already have an account? <Text style={styles.link}>Sign in</Text>
        </Text>
      </Pressable>
      {error ? <Text style={styles.error}>{error}</Text> : null}
    </View>
  );
}

function SignUpForm({
  onBack,
  onLogin,
  onCodeSent,
}: {
  onBack: () => void;
  onLogin: () => void;
  onCodeSent: (email: string, password: string) => void;
}) {
  const [username, setUsername] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function submit() {
    setBusy(true);
    setError("");
    const trimmedEmail = email.trim().toLowerCase();
    const response = await postAuth("signup", {
      email: trimmedEmail,
      username: username.trim(),
      password,
    });
    setBusy(false);
    if (response?.status === 202) {
      onCodeSent(trimmedEmail, password);
      return;
    }
    setError(await messageFrom(response));
  }

  return (
    <View style={styles.cardBody}>
      <BackButton onPress={onBack} />
      <Text style={styles.title}>Create your account</Text>
      <Field
        label="Username"
        value={username}
        onChangeText={setUsername}
        autoComplete="username-new"
        textContentType="username"
        maxLength={30}
      />
      <Text style={styles.hint}>
        3–30 letters, numbers, dots or underscores. People see it on your plans, and you can sign in with it.
      </Text>
      <Field
        label="Email"
        value={email}
        onChangeText={setEmail}
        keyboardType="email-address"
        autoComplete="email"
        textContentType="emailAddress"
      />
      <PasswordField label="Password" value={password} onChangeText={setPassword} isNew />
      <Text style={styles.hint}>At least 10 characters. A short sentence works well.</Text>
      {error ? <Text style={styles.error}>{error}</Text> : null}
      <SubmitButton
        label="Send my code"
        busy={busy}
        disabled={username.trim().length < 3 || !email.trim() || password.length < 10}
        onPress={() => void submit()}
      />
      <Pressable accessibilityRole="button" onPress={onLogin} style={styles.linkRow}>
        <Text style={styles.linkMuted}>
          Have an account?{" "}
          <Text style={styles.link}>Sign in</Text>
        </Text>
      </Pressable>
    </View>
  );
}

function LoginForm({
  onBack,
  onForgot,
  onSession,
  onNeedsVerification,
}: {
  onBack: () => void;
  onForgot: () => void;
  onSession: (response: Response) => Promise<void>;
  onNeedsVerification: (email: string, password: string) => void;
}) {
  // An email address or a username.
  const [login, setLogin] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function submit() {
    setBusy(true);
    setError("");
    const response = await postAuth("login", { login: login.trim(), password });
    if (response?.ok) {
      await onSession(response);
      return;
    }
    setBusy(false);
    // The server names the email to verify, since a username sign-in does not include it.
    if (response?.status === 403) {
      const unverified: { email: string } = await response.json();
      onNeedsVerification(unverified.email, password);
      return;
    }
    setError(await messageFrom(response));
  }

  return (
    <View style={styles.cardBody}>
      <BackButton onPress={onBack} />
      <Text style={styles.title}>Welcome back</Text>
      <Field
        label="Email or username"
        value={login}
        onChangeText={setLogin}
        autoComplete="username"
        textContentType="username"
      />
      <PasswordField label="Password" value={password} onChangeText={setPassword} />
      {error ? <Text style={styles.error}>{error}</Text> : null}
      <SubmitButton
        label="Sign in"
        busy={busy}
        disabled={!login.trim() || !password}
        onPress={() => void submit()}
      />
      <Pressable accessibilityRole="button" onPress={onForgot} style={styles.linkRow}>
        <Text style={styles.link}>Forgot your password?</Text>
      </Pressable>
    </View>
  );
}

// Six boxes over one hidden field, so the phone's one-time-code autofill and pasting work.
function CodeForm({
  title,
  notice,
  email,
  onBack,
  onResend,
  onSubmit,
  onSession,
  children,
  submitLabel = "Verify",
  canSubmit = true,
}: {
  title: string;
  notice: string;
  email: string;
  onBack: () => void;
  onResend: () => Promise<Response | null>;
  onSubmit: (code: string) => Promise<Response | null>;
  onSession: (response: Response) => Promise<void>;
  children?: React.ReactNode;
  submitLabel?: string;
  canSubmit?: boolean;
}) {
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [info, setInfo] = useState(notice);
  const [waitLeft, setWaitLeft] = useState(resendSeconds);
  const input = useRef<TextInput>(null);
  const [shake] = useState(() => new Animated.Value(0));

  useEffect(() => {
    if (waitLeft <= 0) return;
    const timer = setTimeout(() => setWaitLeft((left) => left - 1), 1000);
    return () => clearTimeout(timer);
  }, [waitLeft]);

  async function submit(fullCode: string) {
    setBusy(true);
    setError("");
    const response = await onSubmit(fullCode);
    if (response?.ok) {
      await onSession(response);
      return;
    }
    setBusy(false);
    setError(await messageFrom(response));
    setCode("");
    Animated.sequence(
      [10, -10, 7, -7, 0].map((toValue) =>
        Animated.timing(shake, { toValue, duration: 55, useNativeDriver: true }),
      ),
    ).start();
  }

  async function resend() {
    setError("");
    const response = await onResend();
    if (response && (response.ok || response.status === 429)) {
      setInfo(`We sent a new code to ${email}.`);
      setWaitLeft(resendSeconds);
    } else setError(await messageFrom(response));
  }

  function changeCode(text: string) {
    const digits = text.replace(/\D/g, "").slice(0, 6);
    setCode(digits);
    if (digits.length === 6 && canSubmit && !busy) void submit(digits);
  }

  return (
    <View style={styles.cardBody}>
      <BackButton onPress={onBack} />
      <Text style={styles.title}>{title}</Text>
      <Text style={styles.body}>{info}</Text>
      <Pressable accessibilityRole="none" onPress={() => input.current?.focus()}>
        <Animated.View style={[styles.codeRow, { transform: [{ translateX: shake }] }]}>
          {Array.from({ length: 6 }, (_, index) => (
            <View
              key={index}
              style={[
                styles.codeBox,
                index === code.length && styles.codeBoxActive,
                index < code.length && styles.codeBoxFilled,
              ]}
            >
              <Text style={styles.codeDigit}>{code[index] ?? ""}</Text>
            </View>
          ))}
        </Animated.View>
      </Pressable>
      <TextInput
        ref={input}
        value={code}
        onChangeText={changeCode}
        autoFocus
        keyboardType="number-pad"
        textContentType="oneTimeCode"
        autoComplete="one-time-code"
        maxLength={6}
        accessibilityLabel="6-digit code"
        style={styles.hiddenInput}
      />
      {children}
      {error ? <Text style={styles.error}>{error}</Text> : null}
      <SubmitButton
        label={submitLabel}
        busy={busy}
        disabled={code.length !== 6 || !canSubmit}
        onPress={() => void submit(code)}
      />
      <Pressable
        accessibilityRole="button"
        disabled={waitLeft > 0}
        onPress={() => void resend()}
        style={styles.linkRow}
      >
        <Text style={waitLeft > 0 ? styles.linkMuted : styles.link}>
          {waitLeft > 0 ? `Send a new code in ${waitLeft}s` : "Send a new code"}
        </Text>
      </Pressable>
    </View>
  );
}

function ForgotForm({ onBack, onCodeSent }: { onBack: () => void; onCodeSent: (email: string) => void }) {
  const [email, setEmail] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  async function submit() {
    setBusy(true);
    setError("");
    const trimmedEmail = email.trim().toLowerCase();
    const response = await postAuth("password-reset/code", { email: trimmedEmail });
    setBusy(false);
    if (response?.ok) onCodeSent(trimmedEmail);
    else setError(await messageFrom(response));
  }

  return (
    <View style={styles.cardBody}>
      <BackButton onPress={onBack} />
      <Text style={styles.title}>Reset your password</Text>
      <Text style={styles.body}>Enter your account’s email and we’ll send you a code.</Text>
      <Field
        label="Email"
        value={email}
        onChangeText={setEmail}
        keyboardType="email-address"
        autoComplete="email"
        textContentType="emailAddress"
      />
      {error ? <Text style={styles.error}>{error}</Text> : null}
      <SubmitButton label="Send code" busy={busy} disabled={!email.trim()} onPress={() => void submit()} />
    </View>
  );
}

function ResetForm({
  email,
  onBack,
  onSession,
}: {
  email: string;
  onBack: () => void;
  onSession: (response: Response) => Promise<void>;
}) {
  const [password, setPassword] = useState("");
  return (
    <CodeForm
      title="Choose a new password"
      notice={`If ${email} has an account, a code is on its way.`}
      email={email}
      onBack={onBack}
      onResend={() => postAuth("password-reset/code", { email })}
      onSubmit={(code) => postAuth("password-reset", { email, code, password })}
      onSession={onSession}
      submitLabel="Save and sign in"
      canSubmit={password.length >= 10}
    >
      <PasswordField label="New password" value={password} onChangeText={setPassword} isNew />
      <Text style={styles.hint}>At least 10 characters. Other devices will be signed out.</Text>
    </CodeForm>
  );
}

function Field({
  label,
  ...input
}: { label: string } & React.ComponentProps<typeof TextInput>) {
  const [focused, setFocused] = useState(false);
  return (
    <View style={styles.field}>
      <Text style={styles.fieldLabel}>{label}</Text>
      <TextInput
        autoCapitalize="none"
        autoCorrect={false}
        placeholderTextColor={night.placeholder}
        keyboardAppearance="dark"
        {...input}
        onFocus={() => setFocused(true)}
        onBlur={() => setFocused(false)}
        style={[styles.input, focused && styles.inputFocused]}
      />
    </View>
  );
}

function PasswordField({
  label,
  value,
  onChangeText,
  isNew = false,
}: {
  label: string;
  value: string;
  onChangeText: (text: string) => void;
  isNew?: boolean;
}) {
  const [shown, setShown] = useState(false);
  return (
    <View>
      <Field
        label={label}
        value={value}
        onChangeText={onChangeText}
        secureTextEntry={!shown}
        autoComplete={isNew ? "new-password" : "current-password"}
        textContentType={isNew ? "newPassword" : "password"}
      />
      <Pressable
        accessibilityRole="button"
        accessibilityLabel={shown ? "Hide password" : "Show password"}
        onPress={() => setShown((value) => !value)}
        hitSlop={10}
        style={styles.showPassword}
      >
        <Text style={styles.showPasswordText}>{shown ? "Hide" : "Show"}</Text>
      </Pressable>
    </View>
  );
}

function SubmitButton({
  label,
  busy,
  disabled,
  onPress,
}: {
  label: string;
  busy: boolean;
  disabled: boolean;
  onPress: () => void;
}) {
  return (
    <Pressable
      accessibilityRole="button"
      accessibilityState={{ disabled: disabled || busy, busy }}
      disabled={disabled || busy}
      onPress={onPress}
      style={({ pressed }) => [styles.primary, (disabled || busy) && styles.disabled, pressed && styles.pressed]}
    >
      {busy ? (
        <ActivityIndicator color={night.ink} />
      ) : (
        <>
          <Text style={styles.primaryText}>{label}</Text>
          <Text style={styles.primaryText}>→</Text>
        </>
      )}
    </Pressable>
  );
}

function BackButton({ onPress }: { onPress: () => void }) {
  return (
    <Pressable accessibilityRole="button" accessibilityLabel="Back" onPress={onPress} hitSlop={12} style={styles.back}>
      <Text style={styles.backText}>←</Text>
    </Pressable>
  );
}

const styles = StyleSheet.create({
  root: { flex: 1, backgroundColor: night.deep },
  brand: { position: "absolute", top: 92, left: 24, right: 24 },
  logo: {
    fontFamily: explore.display,
    fontSize: 64,
    lineHeight: 62,
    letterSpacing: -1.5,
    color: night.cream,
    textShadowColor: "#F4D35E55",
    textShadowRadius: 18,
  },
  logoRow: { flexDirection: "row", alignItems: "flex-end" },
  logoDot: { color: night.star },
  // Centred on the dot, which sits low in the line.
  dotStar: {
    position: "absolute",
    left: -6,
    bottom: 2,
    width: 28,
    height: 28,
    borderRadius: 14,
    backgroundColor: "#F4D35E33",
    shadowColor: "#F4D35E",
    shadowOpacity: 1,
    shadowRadius: 18,
    shadowOffset: { width: 0, height: 0 },
  },
  tagline: {
    fontFamily: explore.bodyMedium,
    fontSize: 17,
    color: night.cream,
    textShadowColor: "#0A1433",
    textShadowRadius: 10,
  },
  floating: { position: "absolute", top: 210, left: 0, right: 0, height: 220 },
  ticket: {
    position: "absolute",
    backgroundColor: night.navy,
    borderRadius: 18,
    paddingHorizontal: 16,
    paddingVertical: 12,
    borderWidth: 1,
    borderColor: "#F4D35E59",
    shadowColor: "#000000",
    shadowOpacity: 0.4,
    shadowRadius: 20,
    shadowOffset: { width: 0, height: 14 },
    elevation: 8,
  },
  ticketLeft: { left: 22, top: 10, width: 220 },
  ticketRight: { right: 22, top: 110, width: 190 },
  ticketKicker: { fontFamily: explore.bodyBold, fontSize: 10, letterSpacing: 1.5, color: night.star },
  ticketTitle: { fontFamily: explore.displayBold, fontSize: 22, color: night.cream },
  ticketMeta: { fontFamily: explore.body, fontSize: 12, color: night.muted },
  // The top padding keeps the card clear of the status bar and Dynamic Island. The
  // keyboard-avoiding view replaces its own bottom padding, so the card keeps its gap
  // from the bottom edge with a margin instead.
  sheetArea: { flex: 1, justifyContent: "flex-end", paddingHorizontal: 14, paddingTop: 64 },
  card: {
    maxHeight: "100%",
    marginBottom: 28,
    overflow: "hidden",
    backgroundColor: night.navy,
    borderRadius: 28,
    borderWidth: 1,
    borderColor: night.line,
    shadowColor: "#000000",
    shadowOpacity: 0.45,
    shadowRadius: 30,
    shadowOffset: { width: 0, height: 18 },
    elevation: 12,
  },
  cardBody: { padding: 22, gap: 12 },
  kicker: { fontFamily: explore.bodyBold, fontSize: 11, letterSpacing: 1.6, color: night.star },
  title: { fontFamily: explore.display, fontSize: 36, lineHeight: 36, color: night.cream },
  body: { fontFamily: explore.body, fontSize: 15, lineHeight: 21, color: night.muted },
  hint: { fontFamily: explore.body, fontSize: 12, color: night.muted, marginTop: -4 },
  error: { fontFamily: explore.bodyMedium, fontSize: 14, lineHeight: 20, color: night.error },
  socialButton: {
    minHeight: 52,
    borderRadius: 14,
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "center",
    gap: 10,
  },
  googleButton: { backgroundColor: "#FFFFFF", borderWidth: 1, borderColor: "#DADCE0" },
  googleMark: { fontFamily: explore.bodyBold, fontSize: 20 },
  googleText: { fontFamily: explore.bodyBold, fontSize: 16, color: "#1F1F1F" },
  appleButton: { height: 52, width: "100%" },
  primary: {
    minHeight: 54,
    backgroundColor: night.star,
    borderRadius: 14,
    paddingHorizontal: 18,
    flexDirection: "row",
    alignItems: "center",
    justifyContent: "space-between",
  },
  primaryText: { fontFamily: explore.bodyBold, fontSize: 16, color: night.ink },
  pressed: { opacity: 0.85, transform: [{ scale: 0.985 }] },
  disabled: { opacity: 0.45 },
  linkRow: { alignItems: "center", paddingVertical: 6 },
  link: { fontFamily: explore.bodyBold, fontSize: 14, color: night.star },
  linkMuted: { fontFamily: explore.body, fontSize: 14, color: night.muted },
  field: { gap: 6 },
  fieldLabel: { fontFamily: explore.bodyBold, fontSize: 12, letterSpacing: 0.4, color: night.cream },
  input: {
    minHeight: 50,
    backgroundColor: night.field,
    borderRadius: 12,
    borderWidth: 1.5,
    borderColor: night.fieldLine,
    paddingHorizontal: 14,
    fontFamily: explore.body,
    fontSize: 16,
    color: night.cream,
  },
  inputFocused: { borderColor: night.star },
  showPassword: { position: "absolute", right: 14, bottom: 15 },
  showPasswordText: { fontFamily: explore.bodyBold, fontSize: 13, color: night.muted },
  codeRow: { flexDirection: "row", justifyContent: "space-between", gap: 8, marginVertical: 4 },
  codeBox: {
    flex: 1,
    aspectRatio: 0.82,
    borderRadius: 14,
    borderWidth: 1.5,
    borderColor: night.fieldLine,
    backgroundColor: night.field,
    alignItems: "center",
    justifyContent: "center",
  },
  codeBoxActive: { borderColor: night.star, borderWidth: 2 },
  codeBoxFilled: { backgroundColor: night.cobalt, borderColor: night.muted },
  codeDigit: { fontFamily: explore.display, fontSize: 32, color: night.cream },
  hiddenInput: { position: "absolute", opacity: 0, height: 1, width: 1 },
  back: {
    width: 36,
    height: 36,
    borderRadius: 18,
    backgroundColor: night.cobalt,
    borderWidth: 1,
    borderColor: night.fieldLine,
    alignItems: "center",
    justifyContent: "center",
  },
  backText: { fontSize: 18, color: night.cream },
});

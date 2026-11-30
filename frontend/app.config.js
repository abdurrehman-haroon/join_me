// Adds Google and Apple sign-in to the app only when they are configured, so a
// development build works without either. See README "Sign-in".
//
// - EXPO_PUBLIC_GOOGLE_IOS_CLIENT_ID: the iOS OAuth client ID; its reversed form is the
//   URL scheme Google Sign-In returns to.
// - EXPO_PUBLIC_APPLE_SIGN_IN=true: adds the Sign in with Apple entitlement. The App ID
//   must have the capability, which needs a paid Apple developer account.
const { withEntitlementsPlist } = require("expo/config-plugins");

// Expo applies expo-apple-authentication's plugin whenever the package is installed,
// and that plugin always adds the entitlement. Without EXPO_PUBLIC_APPLE_SIGN_IN this
// removes it again, so builds for a team without the capability still sign.
function withoutAppleSignIn(config) {
  return withEntitlementsPlist(config, (entitlements) => {
    delete entitlements.modResults["com.apple.developer.applesignin"];
    return entitlements;
  });
}

module.exports = ({ config }) => {
  const plugins = [...config.plugins];
  const googleIOSClientID = process.env.EXPO_PUBLIC_GOOGLE_IOS_CLIENT_ID;
  if (googleIOSClientID) {
    const clientPrefix = googleIOSClientID.replace(".apps.googleusercontent.com", "");
    plugins.push([
      "@react-native-google-signin/google-signin",
      { iosUrlScheme: `com.googleusercontent.apps.${clientPrefix}` },
    ]);
  }
  const appleSignIn = process.env.EXPO_PUBLIC_APPLE_SIGN_IN === "true";
  plugins.push(appleSignIn ? "expo-apple-authentication" : withoutAppleSignIn);
  return {
    ...config,
    ios: { ...config.ios, usesAppleSignIn: appleSignIn },
    plugins,
  };
};

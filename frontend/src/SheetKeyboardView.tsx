import { useState, type ReactNode } from "react";
import {
  KeyboardAvoidingView,
  Platform,
  useWindowDimensions,
  type StyleProp,
  type ViewStyle,
} from "react-native";

// Keeps a sheet's content above the keyboard. An iOS sheet starts below the top of the
// screen, which the keyboard's height has to allow for.
export default function SheetKeyboardView({
  style,
  children,
}: {
  style: StyleProp<ViewStyle>;
  children: ReactNode;
}) {
  const screen = useWindowDimensions().height;
  const [height, setHeight] = useState(screen);
  const ios = Platform.OS === "ios";
  return (
    <KeyboardAvoidingView
      style={style}
      behavior={ios ? "padding" : "height"}
      keyboardVerticalOffset={ios ? Math.max(0, screen - height) : 0}
      onLayout={({ nativeEvent }) => setHeight(nativeEvent.layout.height)}
    >
      {children}
    </KeyboardAvoidingView>
  );
}

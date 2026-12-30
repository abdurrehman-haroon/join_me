import { Pressable, StyleSheet, Switch, Text, View } from "react-native";
import { explore as theme } from "./ExploreCards";

// A line with a switch. The whole row is the button: iOS can miss a quick tap
// on the small switch alone.
export default function SwitchRow({
  title,
  note,
  label,
  value,
  onChange,
  disabled = false,
  color,
}: {
  title: string;
  note?: string;
  label: string;
  value: boolean;
  onChange: (value: boolean) => void;
  disabled?: boolean;
  color: string;
}) {
  return (
    <Pressable
      accessibilityRole="switch"
      accessibilityLabel={label}
      accessibilityHint={note}
      accessibilityState={{ checked: value, disabled }}
      disabled={disabled}
      onPress={() => onChange(!value)}
      style={styles.row}
    >
      <View style={styles.words}>
        <Text style={styles.title}>{title}</Text>
        {!!note && <Text style={styles.note}>{note}</Text>}
      </View>
      <View pointerEvents="none">
        <Switch
          value={value}
          disabled={disabled}
          trackColor={{ true: color, false: theme.line }}
          thumbColor={theme.cream}
        />
      </View>
    </Pressable>
  );
}

const styles = StyleSheet.create({
  row: {
    flexDirection: "row",
    alignItems: "center",
    gap: 12,
    minHeight: 48,
    marginTop: 6,
  },
  words: { flex: 1, gap: 2 },
  title: { fontFamily: theme.bodyBold, fontSize: 14, color: theme.ink },
  note: { fontFamily: theme.body, fontSize: 13, color: theme.muted },
});

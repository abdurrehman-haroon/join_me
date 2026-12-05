// The Starry Night palette, shared by the sign-in screen, the night map skin and
// Explore's on-map text. Kept apart from StarryNightSky.tsx so screens that only need
// colours never load the sky's shader.
export const night = {
  deep: "#0A1433", // the darkest sky, and the screen behind everything
  navy: "#12224F", // cards
  cobalt: "#1E3A7B", // raised controls
  line: "#2C4A86", // borders
  field: "#0D1A40", // text fields
  fieldLine: "#5573B3", // text field and code box borders: 3:1 against card and field
  cream: "#F6EFD9", // main text
  muted: "#AFC0DA", // secondary text
  placeholder: "#8597BC",
  star: "#F4D35E", // chrome yellow: stars and the main action
  moon: "#F2A541",
  ink: "#0A1433", // text on yellow
  error: "#FF9B8A",
};

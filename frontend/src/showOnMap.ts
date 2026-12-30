import { createContext, useContext } from "react";
import type { CreatedEvent } from "./Celebration";

// A plan just posted, to land on in Explore. The referrer is its creation's interaction.
export type Arrival = { event: CreatedEvent; referrer: string };

const ShowOnMap = createContext<(arrival: Arrival) => void>(() => {});
export const ShowOnMapProvider = ShowOnMap.Provider;

// Closes whatever is open, on any tab, and lands on the plan in Explore.
export function useShowOnMap() {
  return useContext(ShowOnMap);
}

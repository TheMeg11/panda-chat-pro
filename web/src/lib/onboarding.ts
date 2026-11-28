export type OnboardingState = {
  status: "pending" | "completed" | "skipped";
  tutorialVersion: number;
  outdated: boolean;
};

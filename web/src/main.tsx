import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import "@fontsource-variable/plus-jakarta-sans";
import "@fontsource-variable/vazirmatn";
import "./globals.css";
import { AppProvider } from "@/app-state";
import { App, BootSplash } from "@/App";

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <AppProvider fallback={<BootSplash />}>
      <App />
    </AppProvider>
  </StrictMode>,
);

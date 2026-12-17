import { useEffect, useState } from "react";
import { BrowserRouter, Routes, Route } from "react-router-dom";
import toast, { Toaster } from "react-hot-toast";
import { applyTheme, colors } from "./theme";
import Login from "./Login";
import Layout from "./Layout";
import Dashboard from "./Dashboard";
import DnsServer from "./DnsServer";
import Blocklist from "./Blocklist";
import Security from "./Security";
import Users from "./Users";

export default function App() {
  const [authed, setAuthed] = useState<boolean | null>(null);
  const [darkMode, setDarkMode] = useState(false);
  const [savingTheme, setSavingTheme] = useState(false);

  function onLogin(dark: boolean) {
    applyTheme(dark);
    setDarkMode(dark);
    setAuthed(true);
  }

  useEffect(() => {
    const controller = new AbortController();
    fetch("/api/theme", { signal: controller.signal })
      .then(async (res) => {
        if (!res.ok) throw new Error("Unable to load session");
        const theme = await res.json();
        if (!controller.signal.aborted) onLogin(theme.dark_mode);
      })
      .catch(() => {
        if (!controller.signal.aborted) setAuthed(false);
      });
    return () => controller.abort();
  }, []);

  async function toggleTheme() {
    const next = !darkMode;
    setSavingTheme(true);
    setDarkMode(next);
    applyTheme(next);
    try {
      const response = await fetch("/api/theme", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ dark_mode: next }),
      });
      if (!response.ok) throw new Error("Theme update failed");
    } catch {
      setDarkMode(darkMode);
      applyTheme(darkMode);
      toast.error("Could not save your theme. Please try again.");
    } finally {
      setSavingTheme(false);
    }
  }

  if (authed === null) return null;

  if (!authed) {
    return <Login onLogin={onLogin} />;
  }

  return (
    <>
      <Toaster position="bottom-right" toastOptions={{
        style: { background: colors.surface, color: colors.text, border: `1px solid ${colors.border}` },
      }} />
      <BrowserRouter>
        <Routes>
          <Route element={<Layout onLogout={() => setAuthed(false)} darkMode={darkMode}
            savingTheme={savingTheme} onToggleTheme={toggleTheme} />}>
            <Route path="/" element={<Dashboard />} />
            <Route path="/dns" element={<DnsServer />} />
            <Route path="/blocklist" element={<Blocklist />} />
            <Route path="/security" element={<Security />} />
            <Route path="/users" element={<Users />} />
          </Route>
        </Routes>
      </BrowserRouter>
    </>
  );
}

import { NavLink, Outlet } from "react-router-dom";
import {
  LayoutDashboard,
  Server,
  ShieldBan,
  ShieldCheck,
  Users,
  LogOut,
  Moon,
  Sun,
} from "lucide-react";
import { colors } from "./theme";

const navItems = [
  { to: "/", label: "Dashboard", icon: LayoutDashboard },
  { to: "/dns", label: "DNS", icon: Server },
  { to: "/blocklist", label: "Blocklist", icon: ShieldBan },
  { to: "/security", label: "Security", icon: ShieldCheck },
  { to: "/users", label: "Users", icon: Users },
];

interface LayoutProps {
  onLogout: () => void;
  darkMode: boolean;
  savingTheme: boolean;
  onToggleTheme: () => void;
}

export default function Layout({ onLogout, darkMode, savingTheme, onToggleTheme }: LayoutProps) {
  async function handleLogout() {
    await fetch("/api/logout", { method: "POST", credentials: "same-origin" });
    onLogout();
  }

  return (
    <div style={{ display: "flex", flexDirection: "column", height: "100%" }}>
      <header
        style={{
          display: "flex",
          alignItems: "center",
          height: "60px",
          background: colors.navbar,
          borderBottom: `1px solid ${colors.border}`,
          flexShrink: 0,
        }}>
        <div
          style={{
            display: "flex",
            alignItems: "center",
            padding: "0 1.5rem",
            width: "100%",
            height: "100%",
          }}>
          <div
            style={{
              display: "flex",
              alignItems: "center",
              gap: "0.75rem",
              marginRight: "1rem",
            }}>
            <img
              src="/logo.svg"
              alt="Luna DNS"
              style={{ height: "45px", objectFit: "contain" }}
            />
          </div>

          <nav style={{ display: "flex", gap: "4px", flex: 1 }}>
            {navItems.map((item) => (
              <NavLink
                key={item.to}
                to={item.to}
                end={item.to === "/"}
                style={({ isActive }) => ({
                  display: "flex",
                  alignItems: "center",
                  gap: "0.4rem",
                  padding: "0.4rem 0.9rem",
                  borderRadius: "6px",
                  textDecoration: "none",
                  fontSize: "0.85rem",
                  fontWeight: 500,
                  color: isActive ? colors.accent : colors.navText,
                  background: isActive ? "rgba(239,65,54,0.08)" : "transparent",
                })}>
                <item.icon size={16} />
                {item.label}
              </NavLink>
            ))}
          </nav>

          <button
            type="button"
            className="nav-action"
            aria-label="Dark mode"
            aria-pressed={darkMode}
            title={darkMode ? "Switch to light mode" : "Switch to dark mode"}
            disabled={savingTheme}
            onClick={onToggleTheme}>
            {darkMode ? <Sun size={16} /> : <Moon size={16} />}
          </button>
          <button
            type="button"
            className="nav-action"
            onClick={handleLogout}
            disabled={savingTheme}
            title="Logout">
            <LogOut size={16} />
          </button>
        </div>
      </header>

      <main style={{ flex: 1, overflow: "auto", background: colors.bg }}>
        <div
          style={{ padding: "0 1.5rem" }}>
          <Outlet />
        </div>
      </main>
    </div>
  );
}

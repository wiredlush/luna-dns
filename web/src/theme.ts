export const colors = {
  primary: "var(--brand)",
  accent: "var(--accent)",
  navbar: "var(--navbar)",
  navText: "var(--muted)",
  bg: "var(--page)",
  surface: "var(--surface)",
  text: "var(--text)",
  border: "var(--border)",
  inputBg: "var(--input)",
  danger: "var(--danger)",
  success: "var(--success)",
};

export function applyTheme(dark: boolean) {
  const theme = dark ? "dark" : "light";
  document.documentElement.dataset.theme = theme;
  try {
    // Remember the last appearance for the login screen and the first paint.
    localStorage.setItem("luna-theme", theme);
  } catch {
    // Browser storage is optional.
  }
}

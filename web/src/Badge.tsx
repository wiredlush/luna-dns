import { colors } from "./theme";
interface BadgeProps {
  children: React.ReactNode;
  color?: string;
  mono?: boolean;
}

const defaultColor = colors.navText;

export default function Badge({ children, color, mono }: BadgeProps) {
  const c = color || defaultColor;
  const isDefault = !color;

  return (
    <span
      style={{
        fontSize: "0.7rem",
        color: c,
        background: isDefault ? "var(--tint)" : `color-mix(in srgb, ${c} 10%, transparent)`,
        border: `1px solid ${isDefault ? "var(--hover)" : c}`,
        borderRadius: "9999px",
        padding: "0.15rem 0.5rem",
        fontWeight: 600,
        whiteSpace: "nowrap",
        fontFamily: mono ? "monospace" : undefined,
      }}>
      {children}
    </span>
  );
}

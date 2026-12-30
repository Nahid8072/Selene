import { Button } from "@sakaniui/react";

const actions = [
  { label: "Create Workspace", variant: "primary" as const },
  { label: "Stop Workspace", variant: "secondary" as const },
  { label: "Restart Workspace", variant: "secondary" as const },
  { label: "Destroy Workspace", variant: "outline" as const },
  { label: "View Logs", variant: "ghost" as const },
];

export function WorkspaceActionMenu() {
  return (
    <div className="detail-actions" aria-label="Workspace actions">
      {actions.map((action) => (
        <Button key={action.label} type="button" variant={action.variant} size="sm" disabled>
          {action.label}
        </Button>
      ))}
    </div>
  );
}

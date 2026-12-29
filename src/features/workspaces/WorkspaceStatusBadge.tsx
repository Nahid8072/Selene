import { Badge } from "@sakaniui/react";

function variant(status: string): "success" | "warning" | "danger" | "info" | "neutral" {
  if (status === "ready") return "success";
  if (status === "failed") return "danger";
  if (status === "provisioning" || status === "requested") return "info";
  if (status === "destroying" || status === "stopping") return "warning";
  return "neutral";
}

export function WorkspaceStatusBadge({ status }: { status: string }) {
  return <Badge variant={variant(status)}>{status}</Badge>;
}

/** Tailwind classes shared by the endpoint card badge and the sidebar leaves. */
export function methodBadgeClass(method: string): string {
  switch (method.toLowerCase()) {
    case "get":
      return "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300";
    case "post":
      return "bg-blue-500/10 text-blue-700 dark:text-blue-300";
    case "put":
      return "bg-amber-500/10 text-amber-700 dark:text-amber-300";
    case "patch":
      return "bg-orange-500/10 text-orange-700 dark:text-orange-300";
    case "delete":
      return "bg-red-500/10 text-red-700 dark:text-red-300";
    default:
      return "bg-muted text-muted-foreground";
  }
}

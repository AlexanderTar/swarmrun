import type { ReactNode } from "react";
import {
  Card,
  CardContent,
  CardDescription,
  CardFooter,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";

export const Page = ({ children }: { children: ReactNode }) => (
  <main className="flex min-h-dvh items-center justify-center p-4">{children}</main>
);

/** A small card for the ends of the flow: link unusable, denied, connected. */
export function EndCard({
  icon,
  title,
  description,
  hint,
  actions,
}: {
  icon?: ReactNode;
  title: string;
  description: string;
  hint?: string;
  actions: ReactNode;
}) {
  return (
    <Page>
      <Card className="w-full max-w-sm">
        <CardHeader>
          <CardTitle className="flex items-center gap-2">
            {icon}
            <h1>{title}</h1>
          </CardTitle>
          <CardDescription>{description}</CardDescription>
        </CardHeader>
        {hint && (
          <CardContent>
            <p className="text-muted-foreground">{hint}</p>
          </CardContent>
        )}
        <CardFooter className="flex-col-reverse items-stretch gap-2 sm:flex-row sm:items-center sm:justify-end">
          {actions}
        </CardFooter>
      </Card>
    </Page>
  );
}

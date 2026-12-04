import { type ReactNode, useEffect, useRef } from "react";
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

/** The card's <h1>. Focus lands here on load so a screen reader reads the title first. */
export function Heading({ children }: { children: ReactNode }) {
  const ref = useRef<HTMLHeadingElement>(null);
  useEffect(() => ref.current?.focus(), []);
  return (
    <h1 ref={ref} tabIndex={-1} className="outline-none">
      {children}
    </h1>
  );
}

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
            <Heading>{title}</Heading>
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

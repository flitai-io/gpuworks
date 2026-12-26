import { Stepper, StepperIndicator, StepperItem, StepperList, StepperTitle, StepperTrigger } from "../components/ui/stepper";

/** Progress only. The form's navigation buttons own validation and step changes. */
export function WizardSteps({ current, titles, className }: {
  current: number; titles: readonly string[]; className?: string;
}) {
  return (
    <Stepper value={String(current)} nonInteractive className={className}>
      <StepperList className="w-full">
        {titles.map((title, index) => (
          <StepperItem key={index} value={String(index)} completed={index < current}
            className="min-w-0 grow gap-2 last:grow-0 data-[state=active]:bg-transparent">
            <StepperTrigger className="min-w-0 gap-2 p-0">
              <StepperIndicator className="size-7 rounded-full text-body" />
              <StepperTitle className={index === current ? "font-semibold" : "font-normal text-fg-muted"}>{title}</StepperTitle>
            </StepperTrigger>
            {index < titles.length - 1 && (
              <span aria-hidden="true" className={`h-px min-w-2 flex-1 ${index < current ? "bg-brand" : "bg-border"}`} />
            )}
          </StepperItem>
        ))}
      </StepperList>
    </Stepper>
  );
}

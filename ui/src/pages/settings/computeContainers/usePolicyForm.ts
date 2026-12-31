import { useForm, type DefaultValues, type FieldValues, type UseFormReturn } from "react-hook-form";

/** A form over part of the policy. It follows the policy, but keeps what the reader has changed and not saved: another card's save reads the policy anew. */
export function usePolicyForm<T extends FieldValues>(values: T): UseFormReturn<T> {
  return useForm<T>({ defaultValues: values as DefaultValues<T>, values, resetOptions: { keepDirtyValues: true }, shouldFocusError: false });
}


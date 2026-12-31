import { computeContainerApi } from "../../computeContainerApi";

/**
 * Opens an HTTP port in a new tab. A private port answers a one-time ticket,
 * which is posted as a form field: a ticket is never put into an address.
 * The page opened belongs to the container, so it gets no handle on the console.
 */
export async function openContainerPort(id: string, port: number) {
  const { url, ticket } = await computeContainerApi.openPort(id, port);
  if (!ticket) {
    window.open(url, "_blank", "noopener");
    return;
  }
  const form = document.createElement("form");
  form.method = "post";
  form.action = url;
  form.target = "_blank";
  form.rel = "noopener";
  const field = document.createElement("input");
  field.type = "hidden";
  field.name = "ticket";
  field.value = ticket;
  form.append(field);
  document.body.append(form);
  form.submit();
  form.remove();
}

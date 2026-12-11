/** A key used by the input method stays with the editor, including its final WebKit keydown. */
export function isCompositionKey(event: KeyboardEvent): boolean {
  return event.isComposing || event.keyCode === 229;
}

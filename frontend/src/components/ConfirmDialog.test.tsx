import { describe, expect, it } from "vitest";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { type ConfirmOptions, ConfirmHost, confirmDialog } from "./ConfirmDialog";

function open(options: Partial<ConfirmOptions> = {}): boolean[] {
  const answers: boolean[] = [];
  render(
    <>
      <button onClick={() => void confirmDialog({ title: "Remove lab?", body: "", confirmLabel: "Remove", ...options }).then((ok) => answers.push(ok))}>
        Ask
      </button>
      <ConfirmHost />
    </>,
  );
  act(() => screen.getByRole("button", { name: "Ask" }).focus());
  return answers;
}

const button = (name: string) => screen.getByRole("button", { name });

describe("ConfirmHost", () => {
  it("takes Enter for the button that has the focus", async () => {
    const answers = open();
    await userEvent.keyboard("{Enter}");
    expect(button("Remove")).toHaveFocus();
    await userEvent.tab();
    expect(button("Cancel")).toHaveFocus();
    await userEvent.keyboard("{Enter}");
    await waitFor(() => expect(answers).toEqual([false]));
    expect(screen.queryByRole("dialog")).toBeNull();

    await userEvent.keyboard("{Enter}{Enter}");
    await waitFor(() => expect(answers).toEqual([false, true]));
  });

  it("starts on Cancel when the action is destructive", async () => {
    const answers = open({ danger: true });
    await userEvent.keyboard("{Enter}{Enter}");
    await waitFor(() => expect(answers).toEqual([false]));
  });

  it("does not take a held Enter for an answer", async () => {
    const answers = open();
    await userEvent.keyboard("{Enter}");
    expect(fireEvent.keyDown(button("Remove"), { key: "Enter", repeat: true })).toBe(false);
    expect(answers).toEqual([]);
    expect(fireEvent.keyDown(button("Remove"), { key: "Enter" })).toBe(true);
  });

  it("keeps the focus inside and gives it back", async () => {
    const answers = open({ danger: true });
    await userEvent.keyboard("{Enter}");
    await userEvent.tab();
    expect(button("Remove")).toHaveFocus();
    await userEvent.tab();
    expect(button("Cancel")).toHaveFocus();
    await userEvent.tab({ shift: true });
    expect(button("Remove")).toHaveFocus();
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(answers).toEqual([false]));
    expect(button("Ask")).toHaveFocus();
  });
});

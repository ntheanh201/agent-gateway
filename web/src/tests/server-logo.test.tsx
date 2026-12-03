import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ServerLogo } from "@/components/servers/server-logo";

describe("ServerLogo", () => {
  it("shows a server icon when the server has no logo", () => {
    render(<ServerLogo src={null} name="Notion" />);
    expect(screen.getByRole("img", { name: "Notion logo" })).toBeInTheDocument();
  });

  it("uses the uploaded logo when available", () => {
    render(<ServerLogo src="https://cdn.example/notion.png" name="Notion" />);
    expect(screen.getByRole("img", { name: "Notion logo" })).toHaveAttribute(
      "src",
      "https://cdn.example/notion.png",
    );
  });

  it("falls back to the server icon when the presigned URL fails", () => {
    render(<ServerLogo src="https://cdn.example/missing.png" name="Notion" />);
    const img = screen.getByRole("img", { name: "Notion logo" });
    fireEvent.error(img);
    expect(screen.getByRole("img", { name: "Notion logo" })).not.toHaveAttribute("src");
  });
});

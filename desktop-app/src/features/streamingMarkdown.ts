import { renderMarkdown, stableMarkdownEnd } from "../core/format";

// The completed prefix is DOM, not input to the next parse. Only nodes owned
// by the changing tail may be replaced, preserving selections and code/table
// scroll positions in earlier blocks. No wrapper changes Markdown's layout.
export class StreamingMarkdown {
  private tail = "";
  private nodes: ChildNode[] = [];
  private html = "";
  private initialized = false;

  constructor(
    private readonly target: HTMLElement,
    private readonly render: (text: string) => string = renderMarkdown,
  ) {}

  append(text: string): void {
    this.tail += text.replace(/[\uE000\uE001]/g, "");
  }

  paint(): void {
    this.update(false);
  }

  finish(): void {
    this.update(true);
  }

  private update(final: boolean): void {
    if (!this.initialized) {
      this.initialized = true;
      this.target.replaceChildren();
    }
    let stable = "";
    let tail = "";
    let whole: string | undefined;
    const end = final
      ? this.tail.length
      : stableMarkdownEnd(this.tail, (at) => {
          const prefix = this.tail.slice(0, at);
          const rest = this.tail.slice(at);
          const html = this.render(prefix);
          const next = rest.trimStart();
          // Lists can resume after arbitrary blank lines; quotes and tables can
          // grow on the next line. Keep the required lookahead in the tail.
          if (
            /<\/(?:ul|ol)>$/.test(html) &&
            (!next || (!next.includes("\n") && /^[ \t]*(?:[-*+]?|\d+[.)]?)$/.test(next)))
          )
            return false;
          if (html.endsWith("</blockquote>") && !next && !/\n[ \t]*\n$/.test(prefix)) return false;
          if (html.endsWith("</table></div>") && !rest.includes("\n")) return false;
          if (html.endsWith("</p>") && !rest && !/\n[ \t]*\n$/.test(prefix)) return false;
          const remainder = this.render(rest);
          whole ??= this.render(this.tail);
          if (html + remainder !== whole) return false;
          stable = html;
          tail = remainder;
          return true;
        });
    if (final) stable = this.render(this.tail);
    if (!end) tail = whole ?? this.render(this.tail);
    if (!end && tail === this.html) return;
    for (const node of this.nodes) node.remove();
    this.nodes = [];
    if (stable) this.target.insertAdjacentHTML("beforeend", stable);
    const previous = this.target.lastChild;
    this.target.insertAdjacentHTML("beforeend", tail);
    for (let node = previous ? previous.nextSibling : this.target.firstChild; node; node = node.nextSibling) {
      this.nodes.push(node);
    }
    this.tail = this.tail.slice(end);
    this.html = tail;
  }
}

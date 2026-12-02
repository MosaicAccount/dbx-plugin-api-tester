<script module>
  /** 所有行共用一个离屏 canvas 与 2D 上下文，避免每行各建一份。 */
  const context =
    typeof document === "undefined" ? null : (document.createElement("canvas").getContext?.("2d") ?? null);

  /** 按节点当前字体生成测宽函数；拿不到画布时返回 null。 */
  function measurerFor(style) {
    if (!context) return null;
    // 逐项拼 CSS font shorthand：个别平台会把 fontWeight 算成空串，整串模板会留下双空格。
    const font = [style.fontStyle, style.fontVariant, style.fontWeight, style.fontSize, style.fontFamily]
      .filter(Boolean)
      .join(" ");
    context.font = font;
    return (value) => context.measureText(value).width;
  }
</script>

<script>
  /**
   * 侧栏单行的名称单元格。
   *
   * 搜索时名称超长，不能只做尾部省略——命中词常常落在被省略的尾部。
   * 这里量出可用宽度，把展示文本收成一个围绕命中词的窗口（首尾省略号），
   * 行本身仍是单行、固定行高，悬停也不会因宽度变化而重排。
   *
   * 量宽用离屏 canvas，按节点当前字体计算；拿不到画布时退回普通省略。
   */
  import { buildNameWindow, splitHighlight } from "../lib/model.js";

  let { text, query } = $props();

  /** 名称节点：用来读取可用宽度与当前字体。 */
  let el = $state(null);
  /** 命中窗口；null 表示不裁切（CSS 省略兜底）。 */
  let view = $state(null);

  $effect(() => {
    const node = el;
    const name = text;
    const search = query;
    if (!node) {
      view = null;
      return;
    }
    const style = getComputedStyle(node);
    /*
     * clientWidth 含内边距。搜索态右侧给行内删除按钮预留了固定宽度，
     * 这个宽度来自 CSS 变量（见 styles.css 的 --side-name-gutter）：
     * 直接扣变量而不是读 paddingRight，是因为首帧时 class 可能还没落到 DOM 上，
     * 读到的 padding 是 0，会按更宽的宽度裁窗口，渲染后尾部就被 CSS 省略号吃掉。
     */
    const paddingLeft = parseFloat(style.paddingLeft) || 0;
    const gutter = search ? parseFloat(style.getPropertyValue("--side-name-gutter")) || 0 : 0;
    const available = Math.floor(node.clientWidth - paddingLeft - gutter);
    const measure = measurerFor(style);
    view = measure && available > 0 ? buildNameWindow(name, search, available, measure) : null;
  });

  const parts = $derived(
    view ? splitHighlight(text.slice(view.start, view.end), query) : splitHighlight(text, query),
  );
</script>

<span class="side-name" bind:this={el}>
  {#if view?.lead}…{/if}
  {#each parts as part, index (index)}{#if part.hit}<mark class="search-hit">{part.text}</mark>{:else}{part.text}{/if}{/each}
  {#if view?.trail}…{/if}
</span>

<script>
  /**
   * 带变量高亮的单行输入框。
   *
   * 原生 input 不能给子串上色，所以用「透明文字的真实输入框 + 下层高亮文本」：
   * 输入框只负责光标、选区与滚动，下层负责把 `{{name}}` 标成绿（当前可用）或红
   * （当前环境与全局都没有）。两层的盒子、字体、padding 完全一致，滚动位置同步，
   * 因此看起来就是输入框本身在给变量上色。
   */
  import { tokenizeTemplate } from "../lib/model.js";

  let {
    value = "",
    placeholder = "",
    ariaLabel = "",
    title = undefined,
    variables = null,
    wrapperClass = "",
    oninput = () => {},
    onkeydown = () => {},
  } = $props();

  let field = $state(null);
  let mirror = $state(null);

  const segments = $derived(tokenizeTemplate(value, variables));
  const hasMissing = $derived(segments.some((segment) => segment.state === "missing"));

  /** 输入框内部横向滚动时让高亮层跟着走，否则长 URL 的光标会和文字错位。 */
  function syncScroll() {
    if (!field || !mirror) return;
    mirror.scrollLeft = field.scrollLeft;
    mirror.scrollTop = field.scrollTop;
  }

  $effect(() => {
    // 值变化后内容宽度 / 滚动位置都可能变，补一次同步。
    void value;
    syncScroll();
  });
</script>

<div
  class="template-input {wrapperClass}"
  class:is-missing={hasMissing}
>
  <div class="input template-mirror" aria-hidden="true" bind:this={mirror}>
    <span class="template-line">
      {#each segments as segment, index (index)}<span
          class="template-token"
          class:is-defined={segment.state === "defined"}
          class:is-missing={segment.state === "missing"}>{segment.text}</span
        >{/each}
      {#if !value && placeholder}<span class="template-placeholder">{placeholder}</span>{/if}
    </span>
  </div>
  <input
    class="input template-field"
    type="text"
    spellcheck="false"
    autocomplete="off"
    {value}
    {placeholder}
    {title}
    aria-label={ariaLabel || undefined}
    bind:this={field}
    oninput={(event) => oninput(event.currentTarget.value)}
    onkeydown={(event) => onkeydown(event)}
    onscroll={syncScroll}
  />
</div>

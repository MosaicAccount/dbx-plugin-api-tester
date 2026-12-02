<script>
  /**
   * 按钮与操作区用的小图标。
   *
   * 集中维护一套 16×16 的描边图标，避免各面板各写一份 inline SVG 造成线宽、
   * 尺寸、圆角不一致。图标只用 currentColor 描边，颜色跟随按钮文字，
   * 深浅主题都不用单独适配。
   *
   * 用法：<Icon name="send" />；纯装饰图标自带 aria-hidden，需要读屏时传 label。
   */
  const ICONS = {
    send: ["M14.4 1.9 2.2 6.7l4.4 1.9 1.9 4.4L14.4 1.9Z", "M14.4 1.9 6.6 8.6"],
    cancel: ["M4.2 4.2 11.8 11.8", "M11.8 4.2 4.2 11.8"],
    check: ["M3.1 8.4 6.3 11.6 12.9 5"],
    plus: ["M8 3.2v9.6", "M3.2 8h9.6"],
    format: [
      "M6.3 2.6c-1.8 0-2.6.9-2.6 2.4v1.1c0 1.2-.7 1.8-2 2.1 1.3.3 2 .9 2 2.1V12c0 1.5.8 2.4 2.6 2.4",
      "M9.7 2.6c1.8 0 2.6.9 2.6 2.4v1.1c0 1.2.7 1.8 2 2.1-1.3.3-2 .9-2 2.1V12c0 1.5-.8 2.4-2.6 2.4",
    ],
    save: ["M2.8 2.8h7.7l2.7 2.7v7.7H2.8V2.8Z", "M5.2 2.8v3.5h5.2V2.8", "M5.2 13.2V9.4h5.6v3.8"],
    copy: ["M5.4 5.4h7.2v7.2H5.4Z", "M10.6 5.4V3.4H3.4v7.2h2"],
    connect: ["M5.7 2.4v3.2", "M10.3 2.4v3.2", "M3.7 5.6h8.6v2.2a4.3 4.3 0 0 1-8.6 0V5.6Z", "M8 12.1v1.6"],
    disconnect: ["M8 2.5v5.2", "M11 4.4a4.4 4.4 0 1 1-6 0"],
    discover: ["M7 2.6a4.4 4.4 0 1 0 0 8.8 4.4 4.4 0 0 0 0-8.8Z", "M10.3 10.3 13.6 13.6"],
    file: ["M3.4 2.6h5.8l3.4 3.4v7.4H3.4Z", "M9 2.7v3.5h3.6"],
    import: ["M8 2.4v7.2", "M5.1 6.6 8 9.5l2.9-2.9", "M2.8 12.5h10.4"],
    export: ["M8 9.6V2.4", "M5.1 5.3 8 2.4l2.9 2.9", "M2.8 12.5h10.4"],
    trash: [
      "M2.6 4.2h10.8",
      "M6.3 4.2V2.8h3.4v1.4",
      "M4.2 4.2 4.8 13.3h6.4l.6-9.1",
      "M6.7 6.9v4.1",
      "M9.3 6.9v4.1",
    ],
  };

  let { name, size = 14, strokeWidth = 1.6, label = "" } = $props();

  // 未知名字退回“取消”而不是画一个空框：至少还能看出是个可点的动作。
  const paths = $derived(ICONS[name] ?? ICONS.cancel);
</script>

<svg
  class="icon"
  viewBox="0 0 16 16"
  width={size}
  height={size}
  fill="none"
  stroke="currentColor"
  stroke-width={strokeWidth}
  stroke-linecap="round"
  stroke-linejoin="round"
  aria-hidden={label ? undefined : "true"}
  role={label ? "img" : undefined}
>
  {#if label}<title>{label}</title>{/if}
  {#each paths as d (d)}<path {d} />{/each}
</svg>

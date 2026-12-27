/** Every rule is under `.vk-root`, so the viewer looks the same in a page of its own and
 *  inside the chat, and changes nothing around it. The narrow rules ask how wide the
 *  viewer is, never the window: on the 3D models page it has only part of one. */
export const VIEWER_STYLES = `
.vk-root{--vk-paper:#fbf6ec;--vk-raised:#fffdf8;--vk-ink:#17302f;--vk-soft:#5a6c69;--vk-line:#d9ccb5;--vk-accent:#145651;--vk-on-accent:#fdf8ee;--vk-warm:#a14a24;
container:viewer/size;position:relative;display:grid;grid-template:auto auto minmax(0,1fr) auto/minmax(0,1fr) auto;width:100%;height:100%;min-height:0;overflow:hidden;box-sizing:border-box;background:var(--vk-paper);color:var(--vk-ink);font:14px/1.4 system-ui,sans-serif;text-align:left;outline:none}
.vk-root[data-theme=dark]{--vk-paper:#16191d;--vk-raised:#22272d;--vk-ink:#eceeed;--vk-soft:#a5b0ae;--vk-line:#3a4148;--vk-accent:#8fd0c3;--vk-on-accent:#10201d;--vk-warm:#f0a57c;color-scheme:dark}
.vk-root *{box-sizing:border-box}
.vk-root [hidden]{display:none!important}
.vk-root button,.vk-root select{font:600 13px/1.2 system-ui,sans-serif;color:inherit;background:var(--vk-raised);border:1px solid var(--vk-line);border-radius:7px;padding:7px 11px;min-height:34px;margin:0;cursor:pointer}
.vk-root button{display:inline-flex;align-items:center;justify-content:center;gap:6px;white-space:nowrap}
.vk-root select{max-width:190px;text-overflow:ellipsis}
.vk-root button:hover:not(:disabled),.vk-root select:hover{border-color:var(--vk-accent)}
.vk-root button:disabled{opacity:.42;cursor:default}
.vk-root button[aria-pressed=true]{background:var(--vk-accent);color:var(--vk-on-accent);border-color:var(--vk-accent)}
.vk-root :focus-visible{outline:3px solid #d98830;outline-offset:1px}
.vk-root input[type=range]{accent-color:var(--vk-accent);min-width:0}
.vk-icon{width:17px;height:17px;flex:none;fill:none;stroke:currentColor;stroke-width:1.8;stroke-linecap:round;stroke-linejoin:round}
.vk-row{display:flex;align-items:center;gap:6px;flex-wrap:wrap}
.vk-head{grid-column:1/-1;display:flex;align-items:end;justify-content:space-between;gap:8px 20px;flex-wrap:wrap;padding:10px 16px 8px}
.vk-eyebrow{color:var(--vk-warm);font-size:11px;font-weight:750;letter-spacing:.18em;text-transform:uppercase}
.vk-title{margin:0;font:500 clamp(20px,2.2vw,32px)/1.12 Georgia,'DejaVu Serif',serif;letter-spacing:-.01em}
.vk-about{margin:2px 0 0;color:var(--vk-soft);font-size:13px;max-width:80ch}
.vk-subjects button{border-color:transparent;background:transparent;font:400 18px Georgia,'DejaVu Serif',serif;min-width:70px}
.vk-views{grid-column:1/-1;display:flex;align-items:center;gap:6px 14px;justify-content:space-between;padding:0 16px 8px;min-width:0}
.vk-head[hidden]+.vk-views{padding-top:8px}
.vk-view-list{display:flex;gap:4px;overflow-x:auto;scrollbar-width:thin;min-width:0;padding-bottom:1px}
.vk-view-list button{flex:none;padding:6px 10px;min-height:32px;background:transparent;border-color:transparent}
.vk-view-list button:hover{border-color:var(--vk-line)!important}
.vk-compare{flex:none;flex-wrap:nowrap}
.vk-stage{grid-area:3/1;position:relative;min-width:0;min-height:0;overflow:hidden;display:grid;gap:2px;background:var(--vk-line);touch-action:none;user-select:none;-webkit-user-select:none}
.vk-pane{position:relative;min-width:0;min-height:0;overflow:hidden;cursor:grab;touch-action:none}
.vk-pane:active{cursor:grabbing}
.vk-stage[data-tool=note] .vk-pane,.vk-stage[data-tool=measure] .vk-pane{cursor:crosshair}
.vk-pane canvas{position:absolute;inset:0;width:100%;height:100%;display:block}
.vk-stage[data-stacked=true] .vk-pane{grid-area:1/1}
.vk-stage[data-layout=difference]{background:#000;isolation:isolate}
.vk-stage[data-layout=difference] .vk-pane+.vk-pane canvas{mix-blend-mode:difference}
.vk-label{position:absolute;left:10px;bottom:9px;max-width:calc(100% - 20px);padding:3px 9px;border-radius:6px;background:rgb(255 253 247/88%);color:#17302f;font-size:12.5px;font-weight:680;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;pointer-events:none}
.vk-pane[data-side=right] .vk-label{left:auto;right:140px}
.vk-label small{font-weight:450;font-size:11.5px;color:#54655f;margin-left:7px}
.vk-message{position:absolute;inset:0;display:grid;place-items:center;padding:20px;text-align:center;color:var(--vk-soft);overflow-wrap:anywhere;pointer-events:none}
.vk-message[data-problem=true]{color:#a52a1b;font-weight:600}
.vk-overlay{position:absolute;inset:0;width:100%;height:100%;pointer-events:none;overflow:visible}
.vk-pin{position:absolute;transform:translate(-50%,-50%);min-height:0!important;width:27px;height:27px;padding:0!important;border-radius:50%!important;border:2px solid #fff!important;background:#d6432b!important;color:#fff!important;box-shadow:0 1px 5px #0006;font-weight:800!important}
.vk-pin[data-behind=true]{opacity:.35}
.vk-divider{position:absolute;top:0;bottom:0;width:44px;margin-left:-22px;cursor:ew-resize;touch-action:none;z-index:3}
.vk-divider::before{content:'';position:absolute;inset:0 auto 0 21px;width:2px;background:#fff;box-shadow:0 0 4px #0007}
.vk-divider::after{content:'‹ ›';position:absolute;top:78%;left:4px;width:36px;height:36px;border-radius:50%;display:grid;place-items:center;background:#145651;border:2px solid #fff;color:#fff;font:20px/1 Georgia,serif;box-shadow:0 1px 6px #0006}
.vk-pad{position:absolute;right:10px;bottom:10px;z-index:4;display:grid;grid-template-columns:repeat(3,36px);gap:3px;padding:4px;border-radius:12px;background:color-mix(in srgb,var(--vk-paper) 78%,transparent);touch-action:none}
.vk-pad button{width:36px;height:34px;min-height:0;padding:0;font-size:15px;border-color:transparent;background:var(--vk-raised)}
.vk-compass{position:absolute;right:12px;top:10px;z-index:4;width:78px;height:78px;overflow:visible}
.vk-compass line{stroke:var(--vk-soft);stroke-width:1.6}
.vk-compass g{cursor:pointer}
.vk-compass circle{fill:var(--vk-raised);stroke:var(--vk-accent);stroke-width:1.4}
.vk-compass g:hover circle{fill:var(--vk-accent)}
.vk-compass g:hover text{fill:var(--vk-on-accent)}
.vk-compass text{font:700 9.5px system-ui,sans-serif;fill:var(--vk-ink);text-anchor:middle;dominant-baseline:central}
.vk-rail{position:absolute;left:4px;top:12%;height:66%;width:30px;z-index:4;display:grid;place-items:center}
.vk-rail input{writing-mode:vertical-lr;direction:rtl;height:100%;width:22px;margin:0;opacity:.72}
.vk-rail input:hover,.vk-rail input:focus-visible{opacity:1}
.vk-tools{grid-area:4/1/5/-1;display:flex;align-items:center;gap:7px 12px;flex-wrap:wrap;padding:9px 16px calc(9px + env(safe-area-inset-bottom));border-top:1px solid var(--vk-line)}
.vk-tools .vk-grow{flex:1 1 210px;min-width:0;flex-wrap:nowrap}
.vk-tools .vk-grow input{flex:1}
.vk-joined{display:inline-flex}
.vk-joined button{border-radius:0;margin-left:-1px}
.vk-joined button:first-child{border-radius:7px 0 0 7px;margin:0}
.vk-joined button:last-child{border-radius:0 7px 7px 0}
.vk-root .vk-primary{background:var(--vk-warm);border-color:var(--vk-warm);color:#fff}
.vk-root[data-theme=dark] .vk-primary{color:#231108}
.vk-end{margin-left:auto}
.vk-drawer{grid-area:3/2;width:290px;overflow-y:auto;overscroll-behavior:contain;border-left:1px solid var(--vk-line);background:var(--vk-paper);padding:2px 14px 18px}
.vk-drawer details{border-bottom:1px solid var(--vk-line);padding:9px 0}
.vk-drawer summary{font-weight:700;cursor:pointer}
.vk-drawer label{display:grid;grid-template-columns:86px minmax(0,1fr);align-items:center;gap:8px;margin-top:8px;font-size:13px}
.vk-drawer .vk-check{display:flex;gap:8px;cursor:pointer}
.vk-drawer .vk-row{margin-top:8px}
.vk-drawer p{margin:8px 0 0;color:var(--vk-soft);font-size:13px}
.vk-parts{list-style:none;margin:8px 0 0;padding:0;max-height:300px;overflow-y:auto}
.vk-parts li{display:flex;align-items:center;gap:5px;padding:1px 0}
.vk-parts li button{min-height:28px;padding:3px 7px;border-color:transparent;background:transparent}
.vk-parts li button:first-child{flex:1;min-width:0;justify-content:flex-start;font-weight:500;overflow:hidden}
.vk-parts li button:first-child span{overflow:hidden;text-overflow:ellipsis}
.vk-parts li[data-hidden=true] button:first-child{opacity:.45;text-decoration:line-through}
.vk-parts small{color:var(--vk-soft);font-size:11px}
.vk-facts{display:grid;grid-template-columns:auto 1fr;gap:3px 12px;margin:8px 0 0;font-size:13px;font-variant-numeric:tabular-nums}
.vk-facts dt{color:var(--vk-soft)}
.vk-facts dd{margin:0;text-align:right}
.vk-notes{list-style:none;margin:8px 0 0;padding:0;display:grid;gap:7px}
.vk-notes li{display:grid;grid-template-columns:24px 1fr 30px;gap:6px;align-items:start}
.vk-notes b{display:grid;place-items:center;width:23px;height:23px;border-radius:50%;background:#d6432b;color:#fff;font-size:12px;margin-top:4px}
.vk-notes textarea{width:100%;font:14px/1.35 system-ui,sans-serif;color:inherit;background:var(--vk-raised);border:1px solid var(--vk-line);border-radius:6px;padding:6px 8px;resize:vertical}
.vk-notes button{min-height:30px;padding:0}
.vk-hint{position:absolute;left:50%;bottom:10px;transform:translateX(-50%);z-index:4;max-width:calc(100% - 300px);padding:5px 12px;border-radius:16px;background:color-mix(in srgb,var(--vk-paper) 86%,transparent);color:var(--vk-soft);font-size:12.5px;text-align:center;pointer-events:none}
.vk-controls{grid-template-columns:104px 1fr}
.vk-controls dd{text-align:left}
@container viewer (max-width:1500px){.vk-tools button:not(.vk-primary) .vk-word{display:none}.vk-tools .vk-joined .vk-word{display:inline}}
@container viewer (max-width:820px){
.vk-head{padding:7px 10px 5px;align-items:center;gap:4px 12px}
.vk-about{display:none}
.vk-title{font-size:18px}
.vk-subjects{flex-wrap:nowrap;overflow-x:auto;max-width:100%}
.vk-subjects button{min-width:0;font-size:16px;padding:5px 10px}
.vk-views{padding:0 10px 6px;flex-wrap:wrap}
.vk-view-list,.vk-compare{max-width:100%}
.vk-compare{overflow-x:auto}
.vk-tools{padding:7px 10px calc(7px + env(safe-area-inset-bottom));gap:6px}
.vk-pad,.vk-tools button:not(.vk-primary) .vk-word{display:none!important}
.vk-pane[data-side=right] .vk-label{right:10px}
.vk-hint{bottom:44px;max-width:calc(100% - 24px)}
.vk-tools select{max-width:112px;padding-inline:8px}
.vk-tools button{padding-inline:10px}
.vk-tools .vk-grow{order:-1;flex-basis:100%}
.vk-drawer{grid-area:3/1;align-self:end;z-index:6;width:auto;max-height:62%;border-left:0;border-top:1px solid var(--vk-line);box-shadow:0 -6px 22px #0003}
.vk-compass{width:62px;height:62px}
.vk-notes textarea,.vk-root select{font-size:16px}
.vk-root select{font-weight:500}
}
@container viewer (max-width:560px){
.vk-wide,.vk-root[data-hosted=true] .vk-save{display:none!important}
.vk-tools .vk-primary .vk-word{display:none}
.vk-tools select{max-width:96px}
}
@container viewer (max-height:480px){.vk-head{padding-block:4px 2px}.vk-about,.vk-eyebrow{display:none}.vk-tools{padding-block:5px}}
`

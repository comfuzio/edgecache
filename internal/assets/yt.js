// EdgeCache click-to-play facade for YouTube embeds. Styles are set through
// the DOM (not inline attributes) so strict CSP headers keep working.
(() => {
  const css = (el, s) => Object.assign(el.style, s);
  const init = () => {
    document.querySelectorAll('.ec-yt[data-ec-yt]').forEach((box) => {
      if (box.dataset.ecReady) return;
      box.dataset.ecReady = '1';
      css(box, { position: 'relative', cursor: 'pointer', aspectRatio: '16 / 9', background: '#000', overflow: 'hidden', maxWidth: '100%' });
      const img = box.querySelector('img');
      if (img) css(img, { width: '100%', height: '100%', objectFit: 'cover', display: 'block' });
      const btn = box.querySelector('button');
      if (btn) {
        btn.textContent = '▶';
        css(btn, { position: 'absolute', left: '50%', top: '50%', width: '68px', height: '48px', transform: 'translate(-50%, -50%)', border: '0', borderRadius: '12px', background: 'rgba(0,0,0,.72)', color: '#fff', fontSize: '22px', cursor: 'pointer' });
      }
      box.addEventListener('click', () => {
        const tpl = box.querySelector('template');
        const original = tpl && tpl.content.querySelector('iframe');
        if (!original) return;
        const frame = original.cloneNode(true);
        try {
          const u = new URL(frame.src);
          u.searchParams.set('autoplay', '1');
          frame.src = u.toString();
        } catch (e) { /* keep the original src */ }
        frame.setAttribute('allow', ((frame.getAttribute('allow') || '') + '; autoplay').replace(/^; /, ''));
        css(frame, { position: 'absolute', inset: '0', width: '100%', height: '100%', border: '0' });
        box.replaceChildren(frame);
      }, { once: true });
    });
  };
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();

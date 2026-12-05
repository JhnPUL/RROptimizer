// Animated background: perspective grid + rising embers
(function () {
  const c = document.getElementById('bg');
  const x = c.getContext('2d');
  let w, h, dpr, embers = [], t = 0;
  window.bgBoost = 0; // raised during boost animation
  function resize() {
    dpr = window.devicePixelRatio || 1;
    w = c.clientWidth; h = c.clientHeight;
    c.width = w * dpr; c.height = h * dpr;
    x.setTransform(dpr, 0, 0, dpr, 0, 0);
  }
  function ember() {
    return { x: Math.random() * w, y: h + Math.random() * h * 0.3, r: Math.random() * 1.8 + 0.4, s: Math.random() * 0.6 + 0.25, d: (Math.random() - 0.5) * 0.4, a: Math.random() * 0.6 + 0.3 };
  }
  resize();
  window.addEventListener('resize', resize);
  for (let i = 0; i < 90; i++) { const e = ember(); e.y = Math.random() * h; embers.push(e); }

  function frame() {
    t += 1 + window.bgBoost * 4;
    x.clearRect(0, 0, w, h);
    // horizon glow
    const hz = h * 0.62;
    const g = x.createLinearGradient(0, hz - 140, 0, hz + 40);
    g.addColorStop(0, 'rgba(255,140,20,0)'); g.addColorStop(1, 'rgba(255,140,20,' + (0.07 + window.bgBoost * 0.1) + ')');
    x.fillStyle = g; x.fillRect(0, hz - 140, w, 180);
    // perspective grid
    x.lineWidth = 1;
    const cx = w * 0.62;
    for (let i = -18; i <= 18; i++) {
      x.strokeStyle = 'rgba(255,190,40,' + (0.05 + (i === 0 ? 0.03 : 0)) + ')';
      x.beginPath(); x.moveTo(cx + i * 18, hz); x.lineTo(cx + i * 160, h); x.stroke();
    }
    const off = (t * 0.6) % 40;
    for (let k = 0; k < 14; k++) {
      const p = (k * 40 + off) / 560;
      const y = hz + (h - hz) * p * p;
      x.strokeStyle = 'rgba(255,190,40,' + (0.03 + p * 0.07) + ')';
      x.beginPath(); x.moveTo(0, y); x.lineTo(w, y); x.stroke();
    }
    // embers
    for (const e of embers) {
      e.y -= e.s * (1 + window.bgBoost * 5); e.x += e.d + Math.sin((t + e.x) * 0.01) * 0.2;
      if (e.y < -10) Object.assign(e, ember());
      x.beginPath(); x.arc(e.x, e.y, e.r, 0, Math.PI * 2);
      x.fillStyle = 'rgba(255,' + (150 + Math.floor(e.r * 40)) + ',40,' + e.a + ')';
      x.shadowColor = 'rgba(255,160,30,.9)'; x.shadowBlur = 8; x.fill(); x.shadowBlur = 0;
    }
    requestAnimationFrame(frame);
  }
  frame();
})();

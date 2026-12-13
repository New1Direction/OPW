// A flowing contour field, plotted at screen resolution. No external imagery.
export function plot(canvas) {
  const ctx = canvas.getContext("2d");
  const draw = () => {
    if (!canvas.clientWidth) return;
    const w = canvas.clientWidth, h = canvas.clientHeight;
    const d = Math.min(devicePixelRatio, 2);
    canvas.width = w*d; canvas.height = h*d;
    ctx.scale(d,d);
    const tau = Math.PI * 2, sin = Math.sin, cos = Math.cos;
    const lines = 96;
    const step = Math.max(2, w/620);
    const getY = (x,t) => {
      const a = (x/w-0.5) * Math.max(0.73,w/1500)**0.37;
      const k = a*tau;
      return h * (0.52 + .155*sin(1.77*k-1.27 + 2.35*t)
        + .123*cos(2.58*k + 1.9 - 3.84*t) + .086*sin(k*3.22 - .62 - 1.34*t)
        + (t-0.5)*(.37+.13*cos(k*2.46-.31)));
    };
    let seed = 78154;
    const rand = () => (seed = seed*16807%2147483647)/2147483647;
    for (let i=0; i<lines; i++) {
      const t = i/(lines-1), alpha = .22+.78*sin(t*Math.PI)**.7;
      ctx.beginPath();
      for (let x=-2; x<w+step; x+=step) ctx.lineTo(x,getY(x,t));
      ctx.lineWidth = i%5 ? .52 : .8;
      ctx.strokeStyle = 'rgba(241,93,25,'+alpha*(i%5 ? .38 : .58)+')';
      ctx.stroke();
      ctx.fillStyle='rgba(222,74,8,'+alpha*.79+')';
      for (let x= -5+(i%2)*2.4; x<w; x+=5.4) {
        const y = getY(x,t), r = rand()>.96 ? 1.8 : .6+rand()*.7;
        ctx.fillRect(x,y,r,r);
      }
    }
    // A sparse spray of points beyond the edges of the two folds.
    for (let i=0; i<w*1.8; i++){
      const x=rand()*w, t=rand()>.5?0:1;
      const y=getY(x,t)+(rand()-.5)*h*.49*rand()**.67;
      const r=.4+rand()*1.3;
      ctx.fillStyle='rgba(226,78,12,'+(.1+rand()*.5)+')';
      ctx.fillRect(x,y,r,r);
    }
  };
  new ResizeObserver(draw).observe(canvas);
  draw();
}

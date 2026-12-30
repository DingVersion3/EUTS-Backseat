// Live state from the app. Reconnects by itself if the app restarts.
function listen(onState, onDown) {
  const es = new EventSource('/state');
  es.onmessage = e => onState(JSON.parse(e.data));
  es.onerror = () => onDown && onDown();
}

const MOODS = [
  { text: 'Feeling safe', color: '#63d8b4' },
  { text: 'Getting uneasy', color: '#ffd23f' },
  { text: 'Scared', color: '#ff9a4d' },
  { text: 'Panicking', color: '#ff6f5e' },
];

const FALLBACK = ['#ff9a8a', '#8fb8ff', '#ffd98a', '#9fe6cf', '#d9b3ff', '#ffb3d1'];
function riderColor(r) {
  if (/^#[0-9a-f]{6}$/i.test(r.color)) return r.color;
  let h = 0;
  for (const c of r.id) h = (h * 31 + c.charCodeAt(0)) >>> 0;
  return FALLBACK[h % FALLBACK.length];
}

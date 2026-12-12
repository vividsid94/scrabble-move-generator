// Winny's moves that gave up the most equity vs Wally's move, from GCG notes.
const fs = require('fs'), path = require('path');
const [dir, out] = process.argv.slice(2);
const rows = [];
for (const f of fs.readdirSync(dir).filter(f => f.endsWith('.gcg')).sort()) {
  const lines = fs.readFileSync(path.join(dir, f), 'utf8').split('\n');
  let winnyMove = 0;
  for (let i = 0; i < lines.length; i++) {
    if (!lines[i].startsWith('>Winny:')) continue;
    winnyMove++;
    const notes = [];
    for (let k = i + 1; k < lines.length && lines[k].startsWith('#note '); k++) notes.push(lines[k].slice(6));
    if (notes.length < 2) continue;
    const opts = notes.slice(1).map(n => {
      const m = n.match(/^(->|  )\s*#(\d+)\s+(.+?)\s+\((-?\d+)\)\s+equity\s+(-?[\d.]+)\s+opp\s+([\d.]+)\s+bingo\s+([\d.]+)%/);
      return m && { played: m[1] === '->', rank: +m[2], move: m[3], score: +m[4], eq: +m[5], opp: +m[6], bingo: +m[7] };
    }).filter(Boolean);
    const top = opts.find(o => o.rank === 1), p = opts.find(o => o.played);
    if (!top || !p || p.rank === 1) continue;
    const rack = lines[i].split(/\s+/)[1];
    rows.push({ deal: f.slice(0, 3), result: f.slice(4, 5), winnyMove, rack, rule: notes[0].replace('Winny: ', ''),
      played: `${p.move} (${p.score})`, pe: p.eq, popp: p.opp, pb: p.bingo,
      top: `${top.move} (${top.score})`, te: top.eq, topp: top.opp, tb: top.bingo, gap: top.eq - p.eq });
  }
}
rows.sort((a, b) => b.gap - a.gap);
let md = `# sid6b: Winny's biggest departures from Wally's move (deals 1-26)\n\nSorted by equity given up. Opp = opponent's average reply, Bng = opponent bingo %.\n\n| Deal | Move | Rack | Rule | Played | Opp/Bng | Wally's move | Opp/Bng | Equity given up |\n|---|---|---|---|---|---|---|---|---|\n`;
for (const r of rows) md += `| ${r.deal} (${r.result}) | ${r.winnyMove} | ${r.rack} | ${r.rule} | ${r.played} | ${r.popp}/${r.pb}% | ${r.top} | ${r.topp}/${r.tb}% | **${r.gap.toFixed(1)}** |\n`;
fs.writeFileSync(out, md);
console.log(rows.length, 'departures');
for (const r of rows.slice(0, 15)) console.log(`${r.deal}${r.result} m${r.winnyMove} ${r.rack} [${r.rule}] ${r.played} ${r.popp}/${r.pb}  vs  ${r.top} ${r.topp}/${r.tb}  gap ${r.gap.toFixed(1)}`);

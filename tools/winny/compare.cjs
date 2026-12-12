// First Winny move where two versions' games diverge, per deal.
const fs = require('fs'), path = require('path');
const [dirA, dirB, nameA, nameB, out] = process.argv.slice(2);
const parse = f => {
  const turns = [];
  for (const line of fs.readFileSync(f, 'utf8').split('\n')) {
    if (line.startsWith('>')) turns.push({ line, notes: [] });
    else if (line.startsWith('#note ') && turns.length) turns.at(-1).notes.push(line.slice(6));
  }
  return turns;
};
const files = d => Object.fromEntries(fs.readdirSync(d).filter(f => f.endsWith('.gcg')).map(f => [f.slice(0, 3), f]));
const A = files(dirA), B = files(dirB);
const res = f => { const m = f.match(/^\d+-(\w)-(\d+)-(\d+)/); return `${m[1]} ${m[2]}-${m[3]}`; };
let md = `# Winny: ${nameA} vs ${nameB}, first move they disagree on\n\n`;
md += `Same deal = same draws until the first different move. Moves after that aren't comparable.\n\n`;
let n = 0;
for (const deal of Object.keys(A).sort()) {
  if (!B[deal]) continue;
  const a = parse(path.join(dirA, A[deal])), b = parse(path.join(dirB, B[deal]));
  let i = 0;
  while (i < a.length && i < b.length && a[i].line === b[i].line) i++;
  md += `## Deal ${deal}: ${nameA} ${res(A[deal])}, ${nameB} ${res(B[deal])}\n\n`;
  if (i >= a.length || i >= b.length) { md += `Identical games.\n\n`; continue; }
  n++;
  const words = t => t.line.replace(/^>\w+:\s+/, '');
  md += `Winny's move ${a.slice(0, i + 1).filter(t => t.line.startsWith(">Winny")).length} (turn ${i + 1} of the game)\n\n`;
  md += `- **${nameA}:** \`${words(a[i])}\`\n- **${nameB}:** \`${words(b[i])}\`\n\n`;
  md += `Options (Wally's order; -> = the one played):\n\n\`\`\`\n${nameA}: ${a[i].notes.join('\n' + ' '.repeat(nameA.length + 2))}\n\n${nameB}: ${b[i].notes.join('\n' + ' '.repeat(nameB.length + 2))}\n\`\`\`\n\n`;
}
fs.writeFileSync(out, md);
console.log('deals with a difference:', n);

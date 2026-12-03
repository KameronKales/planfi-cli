// Run with @actual-app/api 26.12.0; the date expansion is the peer's own scheduler.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const api = require('@actual-app/api');

async function main() {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'actual-weekend-'));
  try {
    await api.init({dataDir:work});
    await api.runImport('Weekend recurrence', async () => {});
    const recurrence = {frequency:'monthly', interval:1, start:'2026-01-31',
      patterns:[{type:'day', value:-1}], endMode:'never'};
    const dates = {};
    for (const policy of ['nominal', 'before', 'after']) {
      dates[policy] = await api.getScheduleDates({...recurrence, skipWeekend:policy !== 'nominal',
        weekendSolveMode:policy === 'before' ? 'before' : 'after'}, {start:'2026-01-01',end:'2026-03-31'});
    }
    assert.deepEqual(dates.after, ['2026-02-02','2026-03-02','2026-03-31']);
    console.log(JSON.stringify(dates));
  } finally {
    await api.shutdown();
    fs.rmSync(work, {recursive:true,force:true});
  }
}
main().catch(error => {console.error(error);process.exitCode=1;});

// Runs work(item) for every item, at most limit at once, and returns the results
// in the order of the items. The first failure is thrown at once, and nothing
// new is started after it.
export async function inParallel(items, limit, work) {
  const results = new Array(items.length);
  let next = 0;
  const worker = async () => {
    while (next < items.length) {
      const index = next++;
      try { results[index] = await work(items[index]); } catch (error) { next = items.length; throw error; }
    }
  };
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
  return results;
}

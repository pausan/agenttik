/* imageNeighbours finds the images on either side of `path` in its own folder,
   in the order the Tree lists them. Null when there is nothing to step to, or
   when the listing does not hold the image itself. */
export function imageNeighbours(paths, path, isPicture) {
  const start = path.lastIndexOf("/") + 1;
  const dir = path.slice(0, start);
  const names = [];
  // A listing can hold 200,000 paths, so the folder is compared first.
  for (const p of paths) {
    if (p.startsWith(dir) && p.indexOf("/", start) < 0 && isPicture(p)) names.push(p.slice(start));
  }
  if (names.length < 2) return null;
  names.sort((a, b) => a.localeCompare(b));
  const at = names.indexOf(path.slice(start));
  if (at < 0) return null;
  return {
    prev: at > 0 ? dir + names[at - 1] : "",
    next: at < names.length - 1 ? dir + names[at + 1] : "",
    position: at + 1,
    count: names.length,
  };
}

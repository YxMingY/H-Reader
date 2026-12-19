// The SQLite binding returns bare base64. The memory cache holds complete URLs.
export async function readCover(cache, key, readDisk, decode = decodeImage) {
  const memory = cache.get(key);
  if (memory) {
    try {
      await decode(memory);
      return memory;
    } catch {
      cache.delete(key);
    }
  }
  const encoded = await readDisk();
  try {
    if (!encoded) return '';
    const url = `data:image/jpeg;base64,${encoded}`;
    await decode(url);
    return url;
  } catch {
    // A failed decode is a miss. The caller regenerates just this cover.
    return '';
  }
}

function decodeImage(url) {
  const image = new Image();
  image.src = url;
  return image.decode();
}

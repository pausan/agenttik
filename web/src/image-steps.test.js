import { deepStrictEqual, strictEqual } from "node:assert/strict";
import { test } from "node:test";
import { imageNeighbours } from "./image-steps.js";

const isPicture = (p) => /\.(png|svg)$/.test(p);
const at = (paths, path) => imageNeighbours(paths, path, isPicture);

test("steps stay in the image's folder, in the Tree's order", () => {
  const paths = ["a.png", "img/b.svg", "img/a.png", "img/notes.md", "img/sub/x.png", "img2/c.png", "img/C.png"];
  deepStrictEqual(at(paths, "img/a.png"), { prev: "", next: "img/b.svg", position: 1, count: 3 });
  deepStrictEqual(at(paths, "img/b.svg"), { prev: "img/a.png", next: "img/C.png", position: 2, count: 3 });
  deepStrictEqual(at(paths, "img/C.png"), { prev: "img/b.svg", next: "", position: 3, count: 3 });
});

test("the project's top folder does not reach into the others", () => {
  deepStrictEqual(at(["b.png", "a.png", "img/c.png"], "a.png"), { prev: "", next: "b.png", position: 1, count: 2 });
});

test("a lone image, or one the listing does not hold, has nothing to step to", () => {
  strictEqual(at(["img/a.png", "b.png"], "img/a.png"), null);
  strictEqual(at(["img/a.png", "img/b.png"], "img/gone.png"), null);
  strictEqual(at(["img/a.png", "img/b.png"], "/tmp/a.png"), null);
});

import { EvaHexField } from "@/components/evangelion/hex-field";

// Matching cubic segments follow the outside and inside of the Sliver mark.
// Interpolate them to draw the longitudinal lines, then arch the ribs over them.
type Point = [number, number];
const outer: Point[] = [
  [4, 709],
  [-6, 590],
  [12, 409],
  [146, 268],
  [237, 172],
  [346, 121],
  [454, 103],
  [563, 84],
  [672, 98],
  [760, 133],
  [740, 151],
  [727, 175],
  [727, 199],
  [727, 235],
  [749, 257],
  [773, 281],
  [797, 305],
  [908, 440],
  [908, 593],
  [908, 747],
  [782, 929],
  [583, 929],
  [384, 929],
  [270, 785],
  [254, 619],
];
const inner: Point[] = [
  [4, 709],
  [34, 607],
  [85, 509],
  [155, 434],
  [232, 349],
  [331, 292],
  [448, 292],
  [504, 292],
  [554, 303],
  [590, 322],
  [614, 334],
  [633, 349],
  [650, 367],
  [671, 389],
  [686, 414],
  [698, 442],
  [716, 485],
  [723, 529],
  [723, 564],
  [723, 657],
  [669, 783],
  [510, 783],
  [351, 783],
  [272, 648],
  [254, 619],
];

function line(points: Point[], continuation = false) {
  return points
    .map(([x, y], i) => {
      if (continuation && i === 0) return "";
      const command = i === 0 ? "M" : i % 3 === 1 ? "C" : "";
      return command + Math.round(x) + " " + Math.round(y);
    })
    .join(" ");
}

function sample(curve: Point[], segment: number, t: number): Point {
  const u = 1 - t;
  const weights = [u ** 3, 3 * u * u * t, 3 * u * t * t, t ** 3];
  return weights.reduce<Point>(
    ([x, y], w, i) => {
      const p = curve[3 * segment + i];
      return [x + p[0] * w, y + p[1] * w];
    },
    [0, 0],
  );
}

function wireframe() {
  const strands = Array.from({ length: 31 }, (_, i) => {
    const t = (1 - Math.cos((Math.PI * i) / 30)) / 2;
    return line(
      outer.map(([x, y], j) => [
        x + t * (inner[j][0] - x),
        y + t * (inner[j][1] - y),
      ]),
    );
  });
  const ribs = [20, 16, 15, 5, 5, 16, 22, 19].flatMap((count, segment) =>
    Array.from({ length: count }, (_, i) => {
      const a = sample(outer, segment, i / count);
      const b = sample(inner, segment, i / count);
      const dx = b[0] - a[0];
      const dy = b[1] - a[1];
      return line([
        a,
        [a[0] - dy * 0.33, a[1] + dx * 0.33],
        [b[0] - dy * 0.33, b[1] + dx * 0.33],
        b,
      ]);
    }),
  );
  return [...strands, ...ribs].join("");
}

const mesh = wireframe();
const silhouette = line(outer) + line([...inner].reverse(), true) + "Z";

export default function Emblem() {
  return (
    <div className="eva-emblem" aria-hidden="true">
      <EvaHexField className="eva-lattice" intensity={64} />
      <svg viewBox="0 0 620 440" fill="none" stroke="currentColor">
        <defs>
          <linearGradient id="copper" x2="0.82" y2="1">
            <stop stopColor="#ff6512" />
            <stop offset=".28" stopColor="#ffb35c" />
            <stop offset=".5" stopColor="#ff5a07" />
            <stop offset=".72" stopColor="#ff9b42" />
            <stop offset="1" stopColor="#f34304" />
          </linearGradient>
          <clipPath id="emblem-cut">
            <path d={silhouette} />
          </clipPath>
        </defs>
        <g transform="translate(310 220)">
          <path
            d="M-300 0H300M0 -218V218M-153 -153L153 153M-153 153L153 -153"
            opacity=".45"
            strokeDasharray="3 5"
          />
          <circle r="193" opacity=".5" />
          <circle r="171" opacity=".38" strokeDasharray="2 4" />
          <circle r="143" opacity=".3" />
          <circle
            r="201"
            pathLength="180"
            strokeDasharray=".13 .87"
            strokeWidth="7"
            opacity=".8"
          />
          <circle
            r="204"
            pathLength="36"
            strokeDasharray=".04 .96"
            strokeWidth="13"
          />
          <g className="eva-dial">
            <circle
              r="193"
              pathLength="100"
              strokeDasharray="8 12 1 9 10 10 3 15 7 25"
              strokeWidth="3"
            />
            <path d="M-4 -186H4L0 -178ZM-4 186H4L0 178Z" fill="currentColor" />
          </g>
          <g transform="scale(.32) translate(-456 -512)">
            <path
              d={silhouette}
              fill="#301206"
              stroke="#ff8129"
              strokeWidth="6"
            />
            <path
              d={mesh}
              stroke="url(#copper)"
              strokeWidth="1.8"
              clipPath="url(#emblem-cut)"
            />
          </g>
        </g>
        <path d="M37 76h14m-7 -7v14M558 362h14m-7 -7v14M37 362h14m-7 -7v14M558 76h14m-7 -7v14" />
        <path d="M392 113l56 -56h86M249 316l-58 58H87" opacity=".85" />
        <g fill="currentColor" stroke="none">
          <circle cx="392" cy="113" r="3" />
          <circle cx="249" cy="316" r="3" />
          <text x="457" y="49">
            FIG. 01
          </text>
          <text x="87" y="393">
            SLIVER / C2
          </text>
        </g>
      </svg>
    </div>
  );
}

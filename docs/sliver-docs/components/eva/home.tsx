import AsciinemaPlayer from "@/components/asciinema";
import { EvaStatusPlate } from "@/components/evangelion/sync/status-plate";
import { EvaWaveform } from "@/components/evangelion/waveform";
import {
  faArrowRight,
  faArrowUpRightFromSquare,
  faBookOpen,
  faDownload,
  faPlay,
  faTerminal,
} from "@fortawesome/free-solid-svg-icons";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import Link from "next/link";
import { useState } from "react";
import Emblem from "./emblem";

const intro = { name: "Operator console", src: "/asciinema/intro.cast" };
const guides = [
  { name: "Getting Started", src: "/asciinema/install-1.cast" },
  { name: "Compile from Source", src: "/asciinema/compile-from-source.cast" },
];

function Recordings() {
  const [cast, setCast] = useState(intro);
  const [playing, setPlaying] = useState(false);
  const isIntro = cast === intro;

  return (
    <div className="eva-recordings">
      <section
        className="eva-console"
        id="console"
        aria-labelledby="console-heading"
      >
        <header>
          <FontAwesomeIcon icon={faTerminal} />
          <h2 id="console-heading">{cast.name}</h2>
          <div className="eva-signal" aria-hidden="true">
            <EvaWaveform
              cycles={3}
              speed={0.4}
              paused={!playing}
              colors={{
                background: "transparent",
                signal: "#ff923b",
                offset: "#ff5821",
              }}
            />
          </div>
          <EvaStatusPlate
            live={false}
            tone={playing ? "ok" : "neutral"}
            label={playing ? "Playing" : "Paused"}
          />
        </header>
        <div className="sliver-terminal-frame">
          <AsciinemaPlayer
            key={cast.src}
            src={cast.src}
            className="w-full"
            fit="width"
            rows={isIntro ? "18" : "32"}
            cols={isIntro ? "75" : "133"}
            idleTimeLimit={isIntro ? 60 : 1}
            onPlayingChange={setPlaying}
            autoPlay
            preload
            loop
          />
        </div>
      </section>
      <section className="eva-guides" aria-labelledby="guide-heading">
        <header>
          <FontAwesomeIcon icon={faBookOpen} />
          <h2 id="guide-heading">Quick guides</h2>
          <span className="eva-hatch" />
        </header>
        {guides.map((guide, index) => (
          <div key={guide.name} className="eva-guide">
            <Link href={{ pathname: "/docs", query: { name: guide.name } }}>
              <span>0{index + 1}</span>
              {guide.name}
              <FontAwesomeIcon icon={faArrowRight} />
            </Link>
            <button
              type="button"
              aria-label={`Preview ${guide.name} recording`}
              aria-controls="console"
              aria-pressed={cast === guide}
              title={cast === guide ? "Return to intro" : "Preview recording"}
              onClick={() => {
                setPlaying(false);
                setCast(cast === guide ? intro : guide);
                document
                  .getElementById("console")
                  ?.scrollIntoView({ block: "nearest" });
              }}
            >
              <FontAwesomeIcon icon={faPlay} />
            </button>
          </div>
        ))}
        <Link className="eva-all-guides" href="/tutorials">
          Browse all tutorials <FontAwesomeIcon icon={faArrowRight} />
        </Link>
      </section>
    </div>
  );
}

export default function EvaHome() {
  return (
    <div className="eva-home">
      <section className="eva-hero">
        <div className="eva-intro">
          <p className="eva-kicker">
            <span className="eva-hatch" />
            Operator documentation
          </p>
          <h1>
            Sliver <span>C2</span>
          </h1>
          <p className="eva-description">
            Sliver is a cross-platform command and control framework for
            professional red teams.
          </p>
          <div className="eva-actions">
            <Link
              className="eu-btn"
              data-variant="primary"
              href={{ pathname: "/docs", query: { name: "Getting Started" } }}
            >
              Getting started <FontAwesomeIcon icon={faArrowRight} />
            </Link>
            <a
              className="eu-btn"
              href="https://github.com/BishopFox/sliver/releases/latest"
              target="_blank"
              rel="noopener noreferrer"
            >
              <FontAwesomeIcon icon={faDownload} /> Latest release
            </a>
          </div>
          <div className="eva-resources">
            <a
              href="https://github.com/sliverarmory/sliver-gui/releases/latest"
              target="_blank"
              rel="noreferrer"
            >
              Sliver GUI <FontAwesomeIcon icon={faArrowUpRightFromSquare} />
            </a>
            <a
              href="https://github.com/sliverarmory"
              target="_blank"
              rel="noreferrer"
            >
              Browse the Armory{" "}
              <FontAwesomeIcon icon={faArrowUpRightFromSquare} />
            </a>
          </div>
        </div>
        <Emblem />
      </section>
      <Recordings />
    </div>
  );
}

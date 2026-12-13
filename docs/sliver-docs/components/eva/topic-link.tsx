import { faArrowRight } from "@fortawesome/free-solid-svg-icons";
import { FontAwesomeIcon } from "@fortawesome/react-fontawesome";
import Link from "next/link";

interface TopicLinkProps {
  name: string;
  section: "docs" | "tutorials";
  excerpt?: string;
}

export default function TopicLink({ name, section, excerpt }: TopicLinkProps) {
  return (
    <Link
      className="eva-topic"
      href={{ pathname: `/${section}`, query: { name } }}
      aria-label={name}
    >
      <h2>{name}</h2>
      {excerpt && <p>{excerpt}</p>}
      <span>
        {section === "docs" ? "Open article" : "Start tutorial"}
        <FontAwesomeIcon icon={faArrowRight} />
      </span>
    </Link>
  );
}

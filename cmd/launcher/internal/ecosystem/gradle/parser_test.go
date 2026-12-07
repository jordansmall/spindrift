package gradle

import (
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
)

func lit(host, base string) ecosystem.Declaration {
	return ecosystem.Declaration{Host: host, UpstreamBaseURL: base}
}

func unreadable(expr string) ecosystem.Declaration {
	return ecosystem.Declaration{Unreadable: expr}
}

func TestParseBuildScript(t *testing.T) {
	art := lit("repo.example.com", "https://repo.example.com/maven")
	cases := []struct {
		name     string
		content  string
		want     []ecosystem.Declaration
		namedAny bool
	}{
		{"empty", "", nil, false},
		{"groovy url double", `maven { url "https://repo.example.com/maven/" }`, []ecosystem.Declaration{art}, true},
		{"groovy url single", `maven { url 'https://repo.example.com/maven/' }`, []ecosystem.Declaration{art}, true},
		{"groovy url eq double", `maven { url = "https://repo.example.com/maven/" }`, []ecosystem.Declaration{art}, true},
		{"groovy url eq single", `maven { url = 'https://repo.example.com/maven/' }`, []ecosystem.Declaration{art}, true},
		{"groovy url eq uri double", `maven { url = uri("https://repo.example.com/maven/") }`, []ecosystem.Declaration{art}, true},
		{"groovy url eq uri single", `maven { url = uri('https://repo.example.com/maven/') }`, []ecosystem.Declaration{art}, true},
		{"groovy url uri", `maven { url uri("https://repo.example.com/maven/") }`, []ecosystem.Declaration{art}, true},
		{"groovy url uri single", `maven { url uri('https://repo.example.com/maven/') }`, []ecosystem.Declaration{art}, true},
		{"kotlin url eq uri", `maven { url = uri("https://repo.example.com/maven/") }`, []ecosystem.Declaration{art}, true},
		{"kotlin setUrl", `maven { setUrl("https://repo.example.com/maven/") }`, []ecosystem.Declaration{art}, true},
		{"groovy setUrl single", `maven { setUrl('https://repo.example.com/maven/') }`, []ecosystem.Declaration{art}, true},
		{"newline layout", "maven {\n    url = uri(\"https://repo.example.com/maven\")\n}\n", []ecosystem.Declaration{art}, true},
		{"port kept, query and fragment stripped", `maven { url "https://repo.example.com:8443/maven/?x=1#f" }`,
			[]ecosystem.Declaration{lit("repo.example.com:8443", "https://repo.example.com:8443/maven")}, true},
		{"nested in repositories blocks",
			`pluginManagement { repositories { maven { url "https://repo.example.com/maven" } } }
dependencyResolutionManagement { repositories { maven { url "https://b.example.com/m" } } }
buildscript { repositories { maven { url "https://c.example.com/m" } } }`,
			[]ecosystem.Declaration{art, lit("b.example.com", "https://b.example.com/m"), lit("c.example.com", "https://c.example.com/m")}, true},
		{"multiple blocks in source order",
			`repositories {
  maven { url "https://a.example.com/" }
  mavenCentral()
  maven { url "https://b.example.com/" }
}`,
			[]ecosystem.Declaration{lit("a.example.com", "https://a.example.com"), lit("b.example.com", "https://b.example.com")}, true},
		{"block with credentials and content",
			`maven {
  url "https://repo.example.com/maven"
  credentials { username = "u"; password = "p" }
  content { includeGroup "com.example" }
}`, []ecosystem.Declaration{art}, true},
		{"// in url kept", `maven { url "https://repo.example.com/maven" } // trailing`, []ecosystem.Declaration{art}, true},
		{"line comment hides block", "// maven { url \"https://repo.example.com/maven\" }\n", nil, false},
		{"block comment hides block", "/* maven {\n url \"https://repo.example.com/maven\" } */", nil, false},
		{"comment after url", "maven {\n url \"https://repo.example.com/maven\" // the repo\n /* url \"https://b.example.com\" */\n}", []ecosystem.Declaration{art}, true},
		{"maven in string ignored", `println("maven { url 'https://repo.example.com/maven' }")`, nil, false},
		{"ivy url ignored", `ivy { url "https://repo.example.com/ivy" }`, nil, false},
		{"stray url ignored", `url = "https://repo.example.com/x"`, nil, false},
		{"def url in maven ignored", `maven { def url = "x" }`, nil, false},
		{"mavenCentral google portal ignored", "repositories { mavenCentral(); google(); gradlePluginPortal() }", nil, false},
		{"mavenLocal ignored", "repositories { mavenLocal() }", nil, false},
		{"kotlin shorthand literal", `maven("https://repo.example.com/maven/")`, []ecosystem.Declaration{art}, true},
		{"kotlin shorthand named", `maven(url = "https://repo.example.com/maven/")`, []ecosystem.Declaration{art}, true},
		{"kotlin shorthand uri", `maven(uri("https://repo.example.com/maven/"))`, []ecosystem.Declaration{art}, true},
		{"kotlin shorthand named uri", `maven(url = uri("https://repo.example.com/maven/"))`, []ecosystem.Declaration{art}, true},
		{"kotlin shorthand with action", "maven(\"https://repo.example.com/maven/\") {\n  name = \"x\"\n  url = uri(\"https://b.example.com\")\n}", []ecosystem.Declaration{art}, true},
		{"kotlin shorthand then block", "maven(\"https://repo.example.com/maven/\")\nmaven { url \"https://b.example.com/\" }",
			[]ecosystem.Declaration{art, lit("b.example.com", "https://b.example.com")}, true},
		{"kotlin shorthand unreadable", `maven(repoUrl)`, []ecosystem.Declaration{unreadable("repoUrl")}, true},
		{"kotlin shorthand named unreadable", `maven(url = uri(repoUrl))`, []ecosystem.Declaration{unreadable("uri(repoUrl)")}, true},
		{"kotlin shorthand template", `maven("https://${host}/x") { name = "n" }`, []ecosystem.Declaration{unreadable(`"https://${host}/x"`)}, true},
		{"kotlin shorthand empty", `maven()`, nil, false},
		{"kotlin shorthand non-http reported", `maven("file:///opt/repo")`, []ecosystem.Declaration{unreadable(`"file:///opt/repo"`)}, true},
		{"kotlin shorthand public", `maven("https://plugins.gradle.org/m2/")`,
			[]ecosystem.Declaration{{Host: "plugins.gradle.org", UpstreamBaseURL: "https://plugins.gradle.org/m2", Public: true}}, false},
		{"publishing block skipped", `publishing { repositories { maven { url "https://pub.example.com/m" } } }`, nil, false},
		{"publishing shorthand skipped", `publishing { repositories { maven("https://pub.example.com/m") } }`, nil, false},
		{"publishing unreadable skipped", `publishing { repositories { maven { url = uri(pubUrl) } } }`, nil, false},
		{"publishing beside resolution", "repositories { maven { url \"https://repo.example.com/maven\" } }\npublishing {\n repositories { maven { url \"https://pub.example.com/m\" } }\n}\nrepositories { maven { url \"https://b.example.com/\" } }",
			[]ecosystem.Declaration{art, lit("b.example.com", "https://b.example.com")}, true},
		{"publishing word not a block", `val publishing = 1; maven { url "https://repo.example.com/maven" }`, []ecosystem.Declaration{art}, true},
		{"publishing in string", `println("publishing {"); maven { url "https://repo.example.com/maven" }`, []ecosystem.Declaration{art}, true},
		{"maven without url", `maven { name = "x" }`, nil, false},
		{"unbalanced brace ends at EOF", `maven { url "https://repo.example.com/maven"`, []ecosystem.Declaration{art}, true},

		{"unreadable variable", `maven { url = uri(repoUrl) }`, []ecosystem.Declaration{unreadable("uri(repoUrl)")}, true},
		{"unreadable bare variable", `maven { url repoUrl }`, []ecosystem.Declaration{unreadable("repoUrl")}, true},
		{"unreadable property", `maven { url = uri(property("x")) }`, []ecosystem.Declaration{unreadable(`uri(property("x"))`)}, true},
		{"unreadable provider", `maven { url = uri(providers.gradleProperty("x").get()) }`,
			[]ecosystem.Declaration{unreadable(`uri(providers.gradleProperty("x").get())`)}, true},
		{"unreadable setUrl variable", `maven { setUrl(repoUrl) }`, []ecosystem.Declaration{unreadable("repoUrl")}, true},
		{"unreadable dollar name", `maven { url "$base/x" }`, []ecosystem.Declaration{unreadable(`"$base/x"`)}, true},
		{"unreadable dollar braces", `maven { url = uri("${base}/x") }`, []ecosystem.Declaration{unreadable(`uri("${base}/x")`)}, true},
		{"unreadable kotlin template", `maven { setUrl("https://${host}/x") }`, []ecosystem.Declaration{unreadable(`"https://${host}/x"`)}, true},
		{"unreadable nested quotes in template", `maven { url "${p("a")}/x" }`, []ecosystem.Declaration{unreadable(`"${p("a")}/x"`)}, true},
		{"unreadable concatenation", `maven { url "https://a.example.com/" + p }`, []ecosystem.Declaration{unreadable(`"https://a.example.com/" + p`)}, true},
		{"unreadable multiline concatenation", "maven {\n url \"https://a.example.com/\" +\n   p\n}", []ecosystem.Declaration{unreadable("\"https://a.example.com/\" +\n   p")}, true},
		{"unreadable followed by readable", "maven { url = uri(u) }\nmaven { url \"https://repo.example.com/maven\" }",
			[]ecosystem.Declaration{unreadable("uri(u)"), art}, true},
		{"single-quoted dollar is literal", `maven { url 'https://repo.example.com/$x' }`,
			[]ecosystem.Declaration{lit("repo.example.com", "https://repo.example.com/$x")}, true},
		{"escape left unread", `maven { url "https://repo.example.com/a\\b" }`, []ecosystem.Declaration{unreadable(`"https://repo.example.com/a\\b"`)}, true},

		{"non-http literal reported", `maven { url "file:///opt/repo" }`, []ecosystem.Declaration{unreadable(`"file:///opt/repo"`)}, true},
		{"relative literal reported", `maven { url "../repo" }`, []ecosystem.Declaration{unreadable(`"../repo"`)}, true},
		{"userinfo literal reported masked", `maven { url "https://u:p@repo.example.com/m" }`, []ecosystem.Declaration{unreadable(`"https://REDACTED@repo.example.com/m"`)}, true},
		{"unparseable literal reported without text", `maven { url "http://u:p@[::1" }`, []ecosystem.Declaration{unreadable(`"<unparseable URL>"`)}, true},
		{"dropped literal beside routed", "maven { url \"file:///opt/repo\" }\nmaven { url \"https://repo.example.com/maven\" }",
			[]ecosystem.Declaration{unreadable(`"file:///opt/repo"`), art}, true},
		{"loopback v4 literal reported", `maven { url "http://127.0.0.1:27182/repo/gradle" }`, []ecosystem.Declaration{unreadable(`"http://127.0.0.1:27182/repo/gradle"`)}, true},
		{"loopback v4 range reported", `maven { url "http://127.1.2.3/m" }`, []ecosystem.Declaration{unreadable(`"http://127.1.2.3/m"`)}, true},
		{"loopback v6 reported", `maven { url "http://[::1]:8080/m" }`, []ecosystem.Declaration{unreadable(`"http://[::1]:8080/m"`)}, true},
		{"localhost reported", `maven { url "http://LocalHost:8080/m" }`, []ecosystem.Declaration{unreadable(`"http://LocalHost:8080/m"`)}, true},
		{"loopback beside routed", "maven { url \"http://127.0.0.1:1/m\" }\nmaven { url \"https://repo.example.com/maven\" }",
			[]ecosystem.Declaration{unreadable(`"http://127.0.0.1:1/m"`), art}, true},

		{"groovy url call", `maven { url("https://repo.example.com/maven/") }`, []ecosystem.Declaration{art}, true},
		{"groovy url call single", `maven { url('https://repo.example.com/maven/') }`, []ecosystem.Declaration{art}, true},
		{"groovy url call spaced", `maven { url ("https://repo.example.com/maven/") }`, []ecosystem.Declaration{art}, true},
		{"groovy url call concatenation", `maven { url("https://repo.example.com/") + p }`, []ecosystem.Declaration{unreadable(`("https://repo.example.com/") + p`)}, true},
		{"groovy url call variable", `maven { url(repoUrl) }`, []ecosystem.Declaration{unreadable("(repoUrl)")}, true},

		{"maven central", `maven { url "https://repo.maven.apache.org/maven2/" }`,
			[]ecosystem.Declaration{{Host: "repo.maven.apache.org", UpstreamBaseURL: "https://repo.maven.apache.org/maven2", Public: true}}, false},
		{"maven central 1", `maven { url "https://repo1.maven.org/maven2" }`,
			[]ecosystem.Declaration{{Host: "repo1.maven.org", UpstreamBaseURL: "https://repo1.maven.org/maven2", Public: true}}, false},
		{"plugin portal", `maven { url = uri("https://plugins.gradle.org/m2/") }`,
			[]ecosystem.Declaration{{Host: "plugins.gradle.org", UpstreamBaseURL: "https://plugins.gradle.org/m2", Public: true}}, false},
		{"google", `maven { setUrl("https://maven.google.com") }`,
			[]ecosystem.Declaration{{Host: "maven.google.com", UpstreamBaseURL: "https://maven.google.com", Public: true}}, false},
		{"google download host", `maven { url "https://dl.google.com/dl/android/maven2/" }`,
			[]ecosystem.Declaration{{Host: "dl.google.com", UpstreamBaseURL: "https://dl.google.com/dl/android/maven2", Public: true}}, false},
		{"public uppercase host", `maven { url "https://Repo.Maven.Apache.Org/maven2" }`,
			[]ecosystem.Declaration{{Host: "Repo.Maven.Apache.Org", UpstreamBaseURL: "https://Repo.Maven.Apache.Org/maven2", Public: true}}, false},
		{"public beside private", "maven { url \"https://plugins.gradle.org/m2/\" }\nmaven { url \"https://repo.example.com/maven\" }",
			[]ecosystem.Declaration{{Host: "plugins.gradle.org", UpstreamBaseURL: "https://plugins.gradle.org/m2", Public: true}, art}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, namedAny, err := parseBuildScript(c.content)
			if err != nil {
				t.Fatalf("err = %v", err)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("declarations = %+v, want %+v", got, c.want)
			}
			if namedAny != c.namedAny {
				t.Errorf("namedAny = %v, want %v", namedAny, c.namedAny)
			}
		})
	}
}

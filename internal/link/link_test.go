package link

import "testing"

func TestParse(t *testing.T) {
	cases := map[string]Link{
		"https://central.sonatype.com/artifact/org.slf4j/slf4j-api/2.0.17": {Kind: KindPackage, Ecosystem: "maven", Name: "org.slf4j:slf4j-api", Version: "2.0.17"},
		"pkg:maven/org.slf4j/slf4j-api@2.0.17":                             {Kind: KindPackage, Ecosystem: "maven", Name: "org.slf4j:slf4j-api", Version: "2.0.17"},
		"https://packagist.org/packages/symfony/console":                   {Kind: KindPackage, Ecosystem: "composer", Name: "symfony/console"},
		"pkg:composer/symfony/console@v7.0.0":                              {Kind: KindPackage, Ecosystem: "composer", Name: "symfony/console", Version: "v7.0.0"},
		"https://pkg.go.dev/golang.org/x/net@v0.35.0/http2":                {Kind: KindPackage, Ecosystem: "golang", Name: "golang.org/x/net", Version: "v0.35.0"},
		"pkg:golang/github.com/Azure/azure-sdk-for-go@v1.0.0":              {Kind: KindPackage, Ecosystem: "golang", Name: "github.com/Azure/azure-sdk-for-go", Version: "v1.0.0"},
		"https://pypi.org/project/flask/":                                  {Kind: KindPackage, Ecosystem: "pypi", Name: "flask"},
		"https://pypi.org/project/flask/2.0.0/":                            {Kind: KindPackage, Ecosystem: "pypi", Name: "flask", Version: "2.0.0"},
		"https://www.npmjs.com/package/express":                            {Kind: KindPackage, Ecosystem: "npm", Name: "express"},
		"https://www.npmjs.com/package/@types/node/v/20.1.0":               {Kind: KindPackage, Ecosystem: "npm", Name: "@types/node", Version: "20.1.0"},
		"https://crates.io/crates/serde/1.0.200":                           {Kind: KindPackage, Ecosystem: "cargo", Name: "serde", Version: "1.0.200"},
		"pkg:npm/@scope/pkg@1.2.3":                                         {Kind: KindPackage, Ecosystem: "npm", Name: "@scope/pkg", Version: "1.2.3"},
		"pkg:pypi/requests":                                                {Kind: KindPackage, Ecosystem: "pypi", Name: "requests"},
		"https://github.com/pallets/flask/tree/main":                       {Kind: KindRepo, RepoURL: "https://github.com/pallets/flask.git", Name: "flask", Display: "pallets/flask", Ref: "main"},
		"git@github.com:expressjs/express.git":                             {Kind: KindRepo, RepoURL: "https://github.com/expressjs/express.git", Name: "express", Display: "expressjs/express"},
	}
	for in, want := range cases {
		got, err := Parse(in)
		if err != nil || *got != want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "flask", "https://example.com", "pkg:maven/a", "pkg:maven/a/b/c", "https://pypi.org/", "http://github.com/a/b", "https://pypi.org/user/someone", "https://www.npmjs.com/search/q", "https://packagist.org/packages/symfony", "pkg:composer/console"} {
		if _, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) must fail", in)
		}
	}
	if !Looks("https://x") || !Looks("pkg:npm/a") || Looks("flask") {
		t.Error("Looks is wrong")
	}
}

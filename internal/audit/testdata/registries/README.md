# Published registry fixtures

These unmodified archives supply Maven, Packagist, and NuGet cases for the shared extractor.
The Go and RubyGems fixtures live in the adjacent `golang` and `gem` directories.

| Fixture | Published release | License |
|---|---|---|
| `slf4j-api-2.0.16-sources.jar` | [Maven Central, org.slf4j:slf4j-api 2.0.16](https://repo.maven.apache.org/maven2/org/slf4j/slf4j-api/2.0.16/) | MIT, included at `META-INF/LICENSE.txt` |
| `psr-log-3.0.2.zip` | [Packagist, psr/log 3.0.2](https://packagist.org/packages/psr/log#3.0.2), distribution revision `f16e1d5863e37f8d8c2a01719f5b34baa2b714d3` | MIT, included in the ZIP |
| `humanizer.core.2.14.1.nupkg` | [NuGet, Humanizer.Core 2.14.1](https://www.nuget.org/packages/Humanizer.Core/2.14.1) | MIT, see [Humanizer.LICENSE](Humanizer.LICENSE) from [the exact source revision](https://github.com/Humanizr/Humanizer/blob/3ebc38de585fc641a04b0e78ed69468453b0f8a1/LICENSE) |

Maven Central publishes source archive SHA-1 `68223612de5e53b90b752bbbe520390ae1f104db`.
Packagist publishes the commit-pinned distribution URL. NuGet publishes the [release catalog
entry with its SHA-512 digest](https://api.nuget.org/v3/catalog0/data/2022.01.29.15.16.06/humanizer.core.2.14.1.json).
The local extraction test checks the SHA-256 of each stored archive. The NuGet package
contains prebuilt assemblies and a package manifest. The test reads the manifest without
loading the assemblies.

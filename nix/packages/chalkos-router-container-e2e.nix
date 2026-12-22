# The container test, test/container, as a program. The app container-test runs it.
{ chalkos-router }:
chalkos-router.overrideAttrs {
  pname = "chalkos-router-container-e2e";
  buildPhase = ''
    runHook preBuild
    go test -c -o chalkos-router-container-e2e ./test/container
    runHook postBuild
  '';
  installPhase = ''
    runHook preInstall
    install -Dm755 chalkos-router-container-e2e $out/bin/chalkos-router-container-e2e
    runHook postInstall
  '';
  meta.mainProgram = "chalkos-router-container-e2e";
}

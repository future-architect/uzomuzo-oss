// import_paths.go: PURL → import-path heuristics for source-coupling analysis.
// (Package doc lives in service.go.)

package diet

import (
	"log/slog"
	"strings"

	"github.com/package-url/packageurl-go"
)

// isWorkspaceDep returns true if the PURL represents a local workspace package
// (npm/yarn/pnpm monorepo internal) that should be excluded from diet analysis.
func isWorkspaceDep(purlStr string) bool {
	parsed, err := packageurl.FromString(purlStr)
	if err != nil {
		return false
	}
	if parsed.Type != "npm" {
		return false
	}
	v := parsed.Version
	return v == "0.0.0-use.local" ||
		strings.HasPrefix(v, "workspace:") ||
		strings.HasPrefix(v, "link:") ||
		strings.HasPrefix(v, "file:")
}

// filterWorkspaceDeps removes local workspace packages from the direct deps list.
func filterWorkspaceDeps(purls []string) []string {
	filtered := make([]string, 0, len(purls))
	for _, p := range purls {
		if isWorkspaceDep(p) {
			slog.Debug("skipping workspace dependency", "purl", p)
			continue
		}
		filtered = append(filtered, p)
	}
	return filtered
}

// buildImportPaths creates a mapping from PURL to probable import paths.
// This is a best-effort mapping used for source coupling analysis.
func buildImportPaths(purls []string) map[string][]string {
	result := make(map[string][]string, len(purls))
	for _, p := range purls {
		parsed, err := packageurl.FromString(p)
		if err != nil {
			continue
		}
		var importPath string
		switch parsed.Type {
		case "golang":
			if parsed.Namespace != "" {
				importPath = parsed.Namespace + "/" + parsed.Name
			} else {
				importPath = parsed.Name
			}
		case "npm":
			if parsed.Namespace != "" {
				// packageurl-go already includes '@' in scoped namespaces (e.g. "@types")
				importPath = parsed.Namespace + "/" + parsed.Name
			} else {
				importPath = parsed.Name
			}
		case "pypi":
			if paths := buildPyPIImportPaths(parsed.Name); len(paths) > 0 {
				result[p] = paths
			}
			continue
		case "maven":
			if paths := buildMavenImportPaths(parsed); len(paths) > 0 {
				result[p] = paths
			}
			continue
		default:
			importPath = parsed.Name
		}
		if importPath != "" {
			result[p] = []string{importPath}
		}
	}
	return result
}

// pypiPrefixes lists common PyPI distribution name prefixes that are not part
// of the actual Python import module name (e.g., "python-multipart" is imported
// as "multipart").
var pypiPrefixes = []string{
	"python-",
	"py-",
}

// buildPyPIImportPaths generates candidate Python import module names for a
// PyPI distribution name. The canonical candidate (hyphen→underscore, lowered)
// is added first when it passes validation. Additional candidates are produced
// by stripping well-known prefixes (e.g., "python-", "py-"). Each candidate
// is validated against Python identifier rules before inclusion.
func buildPyPIImportPaths(name string) []string {
	seen := make(map[string]struct{})
	var paths []string

	add := func(p string) {
		if p == "" {
			return
		}
		if !isPythonDottedIdentifierSafe(p) {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}

	// 1. Canonical: replace hyphens with underscores and lowercase.
	canonical := strings.ToLower(strings.ReplaceAll(name, "-", "_"))
	add(canonical)

	lower := strings.ToLower(name)

	// 2. Strip well-known prefixes (e.g., "python-multipart" → "multipart").
	for _, prefix := range pypiPrefixes {
		if after, ok := strings.CutPrefix(lower, prefix); ok && after != "" {
			add(strings.ReplaceAll(after, "-", "_"))
		}
	}

	return paths
}

// isPythonIdentifierSafe reports whether s is a valid Python identifier.
// The first character must be an ASCII letter or underscore; subsequent
// characters may also include ASCII digits.  This filters out candidates that
// can never match a real Python import statement (e.g., names starting with a
// digit).
func isPythonIdentifierSafe(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' {
			continue
		}
		if i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// isPythonDottedIdentifierSafe reports whether s is a valid dot-separated
// Python module path (e.g. "zope.interface").  Each segment between dots must
// satisfy isPythonIdentifierSafe.
func isPythonDottedIdentifierSafe(s string) bool {
	if s == "" {
		return false
	}
	for _, seg := range strings.Split(s, ".") {
		if !isPythonIdentifierSafe(seg) {
			return false
		}
	}
	return true
}

// mavenPackageOverrides maps "groupId/artifactId" to known Java package
// prefixes for libraries where the Maven groupId does not match the actual
// Java package name.  Add new entries to mavenJarPackages instead: a row here
// takes imports away from dependencies that match through a shorter prefix.
var mavenPackageOverrides = map[string][]string{
	"cglib/cglib":                             {"net.sf.cglib"},
	"com.google.code.gson/gson":               {"com.google.gson"},
	"commons-beanutils/commons-beanutils":     {"org.apache.commons.beanutils"},
	"commons-codec/commons-codec":             {"org.apache.commons.codec"},
	"commons-collections/commons-collections": {"org.apache.commons.collections"},
	"commons-io/commons-io":                   {"org.apache.commons.io"},
	"commons-logging/commons-logging":         {"org.apache.commons.logging"},
	"junit/junit":                             {"junit", "org.junit"},
	"log4j/log4j":                             {"org.apache.log4j"},

	// Jackson family: Maven groupId (e.g. com.fasterxml.jackson.core) does not
	// match the actual Java package name (e.g. com.fasterxml.jackson.annotation).
	"com.fasterxml.jackson.core/jackson-annotations":           {"com.fasterxml.jackson.annotation"},
	"com.fasterxml.jackson.core/jackson-databind":              {"com.fasterxml.jackson.databind"},
	"com.fasterxml.jackson.dataformat/jackson-dataformat-csv":  {"com.fasterxml.jackson.dataformat.csv"},
	"com.fasterxml.jackson.dataformat/jackson-dataformat-xml":  {"com.fasterxml.jackson.dataformat.xml"},
	"com.fasterxml.jackson.dataformat/jackson-dataformat-yaml": {"com.fasterxml.jackson.dataformat.yaml"},
	"com.fasterxml.jackson.datatype/jackson-datatype-jsr310":   {"com.fasterxml.jackson.datatype.jsr310"},
	"com.fasterxml.jackson.module/jackson-module-kotlin":       {"com.fasterxml.jackson.module.kotlin"},

	// Guava: Maven groupId is "com.google.guava" but Java packages live under
	// "com.google.common.*".
	"com.google.guava/guava": {"com.google.common"},

	// ANTLR runtime: Maven artifactId "antlr4-runtime" maps to "org.antlr.v4.*",
	// and the ST (StringTemplate) artifact maps to "org.stringtemplate.*".
	"org.antlr/antlr4-runtime": {"org.antlr.v4"},
	"org.antlr/st4":            {"org.stringtemplate"},

	// Trove4j: Maven groupId "net.sf.trove4j" but Java packages are "gnu.trove.*".
	"net.sf.trove4j/trove4j": {"gnu.trove"},

	// Scala standard library: Maven groupId "org.scala-lang" but Java/Scala
	// packages are "scala.*".
	"org.scala-lang/scala-library": {"scala"},
	"org.scala-lang/scala-reflect": {"scala.reflect"},

	// javax.inject: groupId and artifactId both equal "javax.inject", so the
	// heuristic already produces the correct candidate, but an explicit override
	// ensures stability.
	"javax.inject/javax.inject": {"javax.inject"},

	// Spring Boot starters: groupId is always "org.springframework.boot" but each
	// starter pulls in distinct Spring libraries. Without these overrides, ALL starters
	// map to "org.springframework.boot" and receive identical coupling scores (#295).
	"org.springframework.boot/spring-boot-starter":              {"org.springframework.boot"},
	"org.springframework.boot/spring-boot-starter-web":          {"org.springframework.web", "org.springframework.boot.web"},
	"org.springframework.boot/spring-boot-starter-webflux":      {"org.springframework.web.reactive"},
	"org.springframework.boot/spring-boot-starter-data-jpa":     {"org.springframework.data.jpa", "javax.persistence", "jakarta.persistence"},
	"org.springframework.boot/spring-boot-starter-data-redis":   {"org.springframework.data.redis"},
	"org.springframework.boot/spring-boot-starter-data-mongodb": {"org.springframework.data.mongodb"},
	"org.springframework.boot/spring-boot-starter-security":     {"org.springframework.security"},
	"org.springframework.boot/spring-boot-starter-test":         {"org.springframework.boot.test", "org.springframework.test"},
	"org.springframework.boot/spring-boot-starter-actuator":     {"org.springframework.boot.actuate"},
	"org.springframework.boot/spring-boot-starter-validation":   {"javax.validation", "jakarta.validation"},
	"org.springframework.boot/spring-boot-starter-thymeleaf":    {"org.thymeleaf"},
	"org.springframework.boot/spring-boot-starter-mail":         {"org.springframework.mail", "javax.mail", "jakarta.mail"},
	"org.springframework.boot/spring-boot-starter-cache":        {"org.springframework.cache"},
	"org.springframework.boot/spring-boot-starter-aop":          {"org.aspectj", "org.springframework.aop"},
	"org.springframework.boot/spring-boot-starter-batch":        {"org.springframework.batch"},
	"org.springframework.boot/spring-boot-starter-amqp":         {"org.springframework.amqp"},
	"org.springframework.boot/spring-boot-starter-websocket":    {"org.springframework.web.socket"},
	"org.springframework.boot/spring-boot-starter-jdbc":         {"org.springframework.jdbc"},
	"org.springframework.boot/spring-boot-starter-json":         {"com.fasterxml.jackson"},
	"org.springframework.boot/spring-boot-starter-logging":      {"org.slf4j", "ch.qos.logback"},

	// Spring non-starter libraries: groupId "org.springframework" but each
	// library uses a specific sub-package.
	"org.springframework/spring-core":    {"org.springframework.core", "org.springframework.util"},
	"org.springframework/spring-context": {"org.springframework.context"},
	"org.springframework/spring-beans":   {"org.springframework.beans"},
	"org.springframework/spring-web":     {"org.springframework.web"},
	"org.springframework/spring-webmvc":  {"org.springframework.web.servlet"},
	"org.springframework/spring-tx":      {"org.springframework.transaction"},
	"org.springframework/spring-orm":     {"org.springframework.orm"},
	"org.springframework/spring-aop":     {"org.springframework.aop"},
	"org.springframework/spring-jdbc":    {"org.springframework.jdbc"},
	"org.springframework/spring-test":    {"org.springframework.test"},
}

// mavenJarPackages maps "groupId/artifactId" to Java packages (or, where a
// package is shared, class names) of artifacts whose package is not under the
// groupId (#547). The names come from the class lists of published jars. An
// artifact with an empty jar has the names of the jars it pulls in.
//
// The table is used only for dependencies that matched no import otherwise; see
// addMavenJarCoupling. Names are matched with their case. The longest match
// wins, so give sibling jars the packages each one contains: a sibling without a
// row is reported unused, and its imports count for the row that matches.
var mavenJarPackages = map[string][]string{
	// Annotations and code generation.
	"org.projectlombok/lombok": {"lombok"},
	// jsr305 shares javax.annotation with javax.annotation-api and the JDK, so it
	// is listed by class name.
	"com.google.code.findbugs/jsr305":          jsr305Types,
	"com.google.code.findbugs/annotations":     append([]string{"edu.umd.cs.findbugs", "net.jcip.annotations"}, jsr305Types...),
	"com.github.spotbugs/spotbugs-annotations": {"edu.umd.cs.findbugs"},

	// Apache Commons libraries that kept their pre-"org.apache.commons" groupId.
	"commons-cli/commons-cli":                     {"org.apache.commons.cli"},
	"commons-configuration/commons-configuration": {"org.apache.commons.configuration"},
	"commons-dbcp/commons-dbcp":                   {"org.apache.commons.dbcp", "org.apache.commons.jocl"},
	"commons-dbutils/commons-dbutils":             {"org.apache.commons.dbutils"},
	"commons-digester/commons-digester":           {"org.apache.commons.digester"},
	"commons-fileupload/commons-fileupload":       {"org.apache.commons.fileupload"},
	"commons-httpclient/commons-httpclient":       {"org.apache.commons.httpclient"},
	"commons-lang/commons-lang":                   {"org.apache.commons.lang"},
	"commons-net/commons-net":                     {"org.apache.commons.net"},
	"commons-pool/commons-pool":                   {"org.apache.commons.pool"},
	"commons-validator/commons-validator":         {"org.apache.commons.validator"},

	// Hibernate ORM 6+.
	"org.hibernate.orm/hibernate-core":                   {"org.hibernate"},
	"org.hibernate.orm/hibernate-envers":                 {"org.hibernate.envers"},
	"org.hibernate.orm/hibernate-spatial":                {"org.hibernate.spatial"},
	"org.hibernate.orm/hibernate-community-dialects":     {"org.hibernate.community.dialect"},
	"org.hibernate.orm/hibernate-jcache":                 {"org.hibernate.cache.jcache"},
	"org.hibernate.common/hibernate-commons-annotations": {"org.hibernate.annotations.common"},

	// SQL mapping, search and scheduling.
	"org.mybatis/mybatis":                         {"org.apache.ibatis", "com.ibatis"},
	"org.apache.ibatis/ibatis-sqlmap":             {"com.ibatis"},
	"org.mybatis.dynamic-sql/mybatis-dynamic-sql": {"org.mybatis.dynamic.sql"},
	"com.github.jsqlparser/jsqlparser":            {"net.sf.jsqlparser"},
	"org.liquibase/liquibase-core":                {"liquibase"},
	"org.quartz-scheduler/quartz":                 {"org.quartz"},

	// MongoDB: driver-core and driver-sync split com.mongodb.client between them.
	"org.mongodb/bson":                           {"org.bson"},
	"org.mongodb/bson-record-codec":              {"org.bson.codecs.record"},
	"org.mongodb/mongodb-driver-core":            {"com.mongodb", "com.mongodb.client.cursor", "com.mongodb.client.gridfs.codecs", "com.mongodb.client.gridfs.model", "com.mongodb.client.model", "com.mongodb.client.result"},
	"org.mongodb/mongodb-driver-sync":            {"com.mongodb.client"},
	"org.mongodb/mongodb-driver-legacy":          {"com.mongodb"},
	"org.mongodb/mongodb-driver-reactivestreams": {"com.mongodb.reactivestreams"},
	"org.mongodb/mongo-java-driver":              {"com.mongodb", "com.mongodb.client", "com.mongodb.client.gridfs.codecs", "com.mongodb.client.gridfs.model", "com.mongodb.client.model", "com.mongodb.client.result", "org.bson"},

	// HTTP clients.
	"com.squareup.okhttp3/okhttp":                {"okhttp3"},
	"com.squareup.okhttp3/okhttp-jvm":            {"okhttp3"},
	"com.squareup.okhttp3/okhttp-sse":            {"okhttp3.sse"},
	"com.squareup.okhttp3/okhttp-tls":            {"okhttp3.tls"},
	"com.squareup.okhttp3/okhttp-urlconnection":  {"okhttp3.JavaNetAuthenticator", "okhttp3.JavaNetCookieJar"},
	"com.squareup.okhttp3/logging-interceptor":   {"okhttp3.logging"},
	"com.squareup.okhttp3/mockwebserver":         {"okhttp3.mockwebserver"},
	"com.squareup.okhttp3/mockwebserver3":        {"mockwebserver3"},
	"com.squareup.okio/okio":                     {"okio"},
	"com.squareup.okio/okio-jvm":                 {"okio"},
	"com.squareup.retrofit2/retrofit":            {"retrofit2"},
	"com.squareup.retrofit2/converter-gson":      {"retrofit2.converter.gson"},
	"com.squareup.retrofit2/converter-jackson":   {"retrofit2.converter.jackson"},
	"com.squareup.retrofit2/converter-scalars":   {"retrofit2.converter.scalars"},
	"io.github.openfeign/feign-core":             {"feign"},
	"io.github.openfeign/feign-gson":             {"feign.gson"},
	"io.github.openfeign/feign-httpclient":       {"feign.httpclient"},
	"io.github.openfeign/feign-jackson":          {"feign.jackson"},
	"io.github.openfeign/feign-okhttp":           {"feign.okhttp"},
	"io.github.openfeign/feign-slf4j":            {"feign.slf4j"},
	"io.github.openfeign.form/feign-form":        {"feign.form"},
	"io.github.openfeign.form/feign-form-spring": {"feign.form.spring"},
	"com.konghq/unirest-java":                    {"kong.unirest"},

	// Apache HttpComponents 4: httpcore owns org.apache.http itself.
	"org.apache.httpcomponents/httpcore":         {"org.apache.http"},
	"org.apache.httpcomponents/httpclient":       {"org.apache.http.auth", "org.apache.http.client", "org.apache.http.conn", "org.apache.http.cookie", "org.apache.http.impl.auth", "org.apache.http.impl.client", "org.apache.http.impl.conn", "org.apache.http.impl.cookie", "org.apache.http.impl.execchain"},
	"org.apache.httpcomponents/httpmime":         {"org.apache.http.entity.mime"},
	"org.apache.httpcomponents/fluent-hc":        {"org.apache.http.client.fluent"},
	"org.apache.httpcomponents/httpclient-cache": {"org.apache.http.client.cache", "org.apache.http.impl.client.cache"},
	"org.apache.httpcomponents/httpcore-nio":     {"org.apache.http.nio", "org.apache.http.impl.nio"},
	"org.apache.httpcomponents/httpasyncclient":  {"org.apache.http.nio.client", "org.apache.http.nio.conn", "org.apache.http.impl.nio.client", "org.apache.http.impl.nio.conn"},

	// Apache HttpComponents 5.
	"org.apache.httpcomponents.client5/httpclient5":        {"org.apache.hc.client5"},
	"org.apache.httpcomponents.client5/httpclient5-fluent": {"org.apache.hc.client5.http.fluent"},
	"org.apache.httpcomponents.client5/httpclient5-cache":  {"org.apache.hc.client5.http.cache", "org.apache.hc.client5.http.impl.cache", "org.apache.hc.client5.http.schedule"},
	"org.apache.httpcomponents.core5/httpcore5":            {"org.apache.hc.core5"},
	"org.apache.httpcomponents.core5/httpcore5-h2":         {"org.apache.hc.core5.http2"},

	// Reactive libraries. The reactor-netty jar is empty; its classes come from
	// reactor-netty-core and reactor-netty-http.
	"io.projectreactor/reactor-core":             {"reactor.adapter", "reactor.core", "reactor.util"},
	"io.projectreactor/reactor-test":             {"reactor.test"},
	"io.projectreactor.addons/reactor-extra":     {"reactor.bool", "reactor.cache", "reactor.extra", "reactor.function", "reactor.math", "reactor.retry", "reactor.scheduler", "reactor.swing"},
	"io.projectreactor.kafka/reactor-kafka":      {"reactor.kafka"},
	"io.projectreactor.netty/reactor-netty":      {"reactor.netty", "reactor.netty.http"},
	"io.projectreactor.netty/reactor-netty-core": {"reactor.netty"},
	"io.projectreactor.netty/reactor-netty-http": {"reactor.netty.http"},
	"io.reactivex/rxjava":                        {"rx"},
	"io.reactivex/rxjava-reactive-streams":       {"rx.RxReactiveStreams", "rx.internal.reactivestreams"},
	"io.reactivex.rxjava2/rxjava":                {"io.reactivex"},

	// API documentation and GraphQL.
	"io.swagger.core.v3/swagger-annotations":         {"io.swagger.v3.oas.annotations"},
	"io.swagger.core.v3/swagger-annotations-jakarta": {"io.swagger.v3.oas.annotations"},
	"io.swagger.core.v3/swagger-core":                {"io.swagger.v3.core"},
	"io.swagger.core.v3/swagger-core-jakarta":        {"io.swagger.v3.core"},
	"io.swagger.core.v3/swagger-models":              {"io.swagger.v3.oas.models"},
	"io.swagger.core.v3/swagger-models-jakarta":      {"io.swagger.v3.oas.models"},
	"io.springfox/springfox-swagger2":                {"springfox.documentation.swagger2"},
	"com.graphql-java/graphql-java":                  {"graphql"},
	"com.graphql-java/graphql-java-extended-scalars": {"graphql.scalars"},
	"com.graphql-java-kickstart/graphql-java-tools":  {"graphql.kickstart.tools", "com.coxautodev.graphql.tools"},

	// JSON, XML, CSV and office documents.
	"com.fasterxml.woodstox/woodstox-core":   {"com.ctc.wstx"},
	"org.codehaus.woodstox/stax2-api":        {"org.codehaus.stax2"},
	"com.googlecode.json-simple/json-simple": {"org.json.simple"},
	"net.sf.json-lib/json-lib":               {"net.sf.json"},
	"dom4j/dom4j":                            {"org.dom4j"},
	"jaxen/jaxen":                            {"org.jaxen"},
	"org.jdom/jdom2":                         {"org.jdom2"},
	"xerces/xercesimpl":                      {"org.apache.xerces", "org.apache.xml.serialize", "org.apache.html", "org.apache.wml"},
	"wsdl4j/wsdl4j":                          {"javax.wsdl", "com.ibm.wsdl"},
	"axis/axis":                              {"org.apache.axis"},
	"net.sf.opencsv/opencsv":                 {"au.com.bytecode.opencsv"},
	"net.sf.supercsv/super-csv":              {"org.supercsv"},
	"net.sourceforge.jexcelapi/jxl":          {"jxl"},
	"org.apache.poi/poi-ooxml-schemas":       {"org.openxmlformats.schemas", "com.microsoft.schemas", "org.etsi.uri", "org.w3.x2000"},
	"org.apache.poi/poi-ooxml-lite":          {"org.openxmlformats.schemas", "com.microsoft.schemas", "org.etsi.uri", "org.w3.x2000"},
	"org.apache.poi/poi-ooxml-full":          {"org.openxmlformats.schemas", "com.microsoft.schemas", "org.etsi.uri", "org.w3.x2000"},
	"org.apache.poi/ooxml-schemas":           {"org.openxmlformats.schemas", "com.microsoft.schemas"},
	"org.apache.pdfbox/fontbox":              {"org.apache.fontbox"},
	"com.github.librepdf/openpdf":            {"com.lowagie"},

	// Web frameworks and templates. struts2-core bundled XWork from 2.5 to 6.
	"org.apache.struts/struts2-core":              {"org.apache.struts2", "com.opensymphony.xwork2"},
	"org.apache.struts/struts2-convention-plugin": {"org.apache.struts2.convention"},
	"org.apache.struts/struts2-json-plugin":       {"org.apache.struts2.json"},
	"org.apache.struts/struts2-rest-plugin":       {"org.apache.struts2.rest"},
	"org.apache.struts.xwork/xwork-core":          {"com.opensymphony.xwork2"},
	"org.freemarker/freemarker":                   {"freemarker"},
	"velocity/velocity":                           {"org.apache.velocity"},

	// Security.
	"org.bitbucket.b_c/jose4j":   {"org.jose4j"},
	"com.microsoft.azure/msal4j": {"com.microsoft.aad.msal4j"},
	"com.googlecode.owasp-java-html-sanitizer/owasp-java-html-sanitizer": {"org.owasp.html"},
	"org.apache.santuario/xmlsec":                                        {"org.apache.xml.security"},
	"com.github.mwiede/jsch":                                             {"com.jcraft.jsch"},
	"com.sun.mail/javax.mail":                                            {"javax.mail"},

	// Logging and metrics.
	"ch.qos.reload4j/reload4j":                   {"org.apache.log4j"},
	"org.apache.logging.log4j/log4j-1.2-api":     {"org.apache.log4j"},
	"io.dropwizard.metrics/metrics-core":         {"com.codahale.metrics"},
	"io.dropwizard.metrics/metrics-annotation":   {"com.codahale.metrics.annotation"},
	"io.dropwizard.metrics/metrics-caffeine":     {"com.codahale.metrics.caffeine"},
	"io.dropwizard.metrics/metrics-graphite":     {"com.codahale.metrics.graphite"},
	"io.dropwizard.metrics/metrics-healthchecks": {"com.codahale.metrics.health"},
	"io.dropwizard.metrics/metrics-httpclient":   {"com.codahale.metrics.httpclient"},
	"io.dropwizard.metrics/metrics-jdbi3":        {"com.codahale.metrics.jdbi3"},
	"io.dropwizard.metrics/metrics-jersey2":      {"com.codahale.metrics.jersey2"},
	"io.dropwizard.metrics/metrics-jetty9":       {"com.codahale.metrics.jetty9"},
	"io.dropwizard.metrics/metrics-jmx":          {"com.codahale.metrics.jmx"},
	"io.dropwizard.metrics/metrics-json":         {"com.codahale.metrics.json"},
	"io.dropwizard.metrics/metrics-jvm":          {"com.codahale.metrics.jvm"},
	"io.dropwizard.metrics/metrics-logback":      {"com.codahale.metrics.logback"},
	"io.dropwizard.metrics/metrics-servlets":     {"com.codahale.metrics.servlets"},
	"io.zipkin.brave/brave":                      {"brave"},
	"com.newrelic.agent.java/newrelic-api":       {"com.newrelic.api.agent"},

	// Utilities.
	"joda-time/joda-time":                                {"org.joda.time"},
	"joda-time/joda-time-jsptags":                        {"org.joda.time.contrib.jsptag"},
	"com.github.ben-manes.caffeine/caffeine":             {"com.github.benmanes.caffeine"},
	"com.github.ben-manes.caffeine/guava":                {"com.github.benmanes.caffeine.guava"},
	"com.github.ben-manes.caffeine/jcache":               {"com.github.benmanes.caffeine.jcache"},
	"com.googlecode.libphonenumber/libphonenumber":       {"com.google.i18n.phonenumbers"},
	"com.googlecode.juniversalchardet/juniversalchardet": {"org.mozilla.universalchardet"},
	"com.github.albfernandez/juniversalchardet":          {"org.mozilla.universalchardet"},
	"com.googlecode.xmemcached/xmemcached":               {"net.rubyeye.xmemcached", "com.google.code.yanf4j"},
	"com.drewnoakes/metadata-extractor":                  {"com.drew"},
	"com.bucket4j/bucket4j-core":                         {"io.github.bucket4j"},
	"io.github.java-diff-utils/java-diff-utils":          {"com.github.difflib", "difflib"},
	"com.github.oshi/oshi-core":                          {"oshi"},
	"com.netflix.eureka/eureka-client":                   {"com.netflix.appinfo", "com.netflix.discovery"},
	"info.picocli/picocli":                               {"picocli"},
	"args4j/args4j":                                      {"org.kohsuke.args4j"},
	"net.sf.jopt-simple/jopt-simple":                     {"joptsimple"},
	"net.java.dev.jna/jna":                               {"com.sun.jna"},
	"net.java.dev.jna/jna-platform":                      {"com.sun.jna.platform"},
	"net.sf.dozer/dozer":                                 {"org.dozer"},
	"org.java-websocket/java-websocket":                  {"org.java_websocket"},
	"aopalliance/aopalliance":                            {"org.aopalliance"},
	"oro/oro":                                            {"org.apache.oro"},
	"org.apache.ant/ant":                                 {"org.apache.tools"},
	"org.apache.ant/ant-launcher":                        {"org.apache.tools.ant.launch"},
	"org.javassist/javassist":                            {"javassist"},
	"org.ow2.asm/asm":                                    {"org.objectweb.asm"},
	"org.ow2.asm/asm-commons":                            {"org.objectweb.asm.commons"},
	"org.ow2.asm/asm-tree":                               {"org.objectweb.asm.tree"},
	"org.ow2.asm/asm-analysis":                           {"org.objectweb.asm.tree.analysis"},
	"org.ow2.asm/asm-util":                               {"org.objectweb.asm.util"},
	"org.codehaus.groovy/groovy":                         {"groovy", "groovy.xml.QName"},
	"org.codehaus.groovy/groovy-all":                     {"groovy", "groovy.json", "groovy.util.XmlNodePrinter", "groovy.util.XmlParser", "groovy.util.XmlSlurper", "groovy.util.slurpersupport", "groovy.xml", "groovy.xml.QName"},
	"org.codehaus.groovy/groovy-json":                    {"groovy.json"},
	"org.codehaus.groovy/groovy-xml":                     {"groovy.util.XmlNodePrinter", "groovy.util.XmlParser", "groovy.util.XmlSlurper", "groovy.util.slurpersupport", "groovy.xml"},
	"org.apache.groovy/groovy":                           {"groovy", "org.codehaus.groovy"},
	"org.apache.groovy/groovy-ant":                       {"groovy.ant", "org.codehaus.groovy.ant"},
	"org.apache.groovy/groovy-cli-commons":               {"groovy.cli.commons"},
	"org.apache.groovy/groovy-cli-picocli":               {"groovy.cli.picocli"},
	"org.apache.groovy/groovy-console":                   {"groovy.console"},
	"org.apache.groovy/groovy-contracts":                 {"groovy.contracts"},
	"org.apache.groovy/groovy-csv":                       {"groovy.csv"},
	"org.apache.groovy/groovy-ginq":                      {"groovy.ginq"},
	"org.apache.groovy/groovy-grape-ivy":                 {"groovy.grape.ivy"},
	"org.apache.groovy/groovy-grape-maven":               {"groovy.grape.maven"},
	"org.apache.groovy/groovy-groovydoc":                 {"org.codehaus.groovy.groovydoc", "org.codehaus.groovy.tools.groovydoc"},
	"org.apache.groovy/groovy-http-builder":              {"groovy.http"},
	"org.apache.groovy/groovy-jmx":                       {"groovy.jmx"},
	"org.apache.groovy/groovy-json":                      {"groovy.json"},
	"org.apache.groovy/groovy-jsr223":                    {"org.codehaus.groovy.jsr223"},
	"org.apache.groovy/groovy-macro":                     {"org.codehaus.groovy.macro"},
	"org.apache.groovy/groovy-markdown":                  {"groovy.markdown"},
	"org.apache.groovy/groovy-servlet":                   {"groovy.servlet"},
	"org.apache.groovy/groovy-sql":                       {"groovy.sql"},
	"org.apache.groovy/groovy-swing":                     {"groovy.swing"},
	"org.apache.groovy/groovy-templates":                 {"groovy.text"},
	"org.apache.groovy/groovy-test":                      {"groovy.mock", "groovy.test"},
	"org.apache.groovy/groovy-test-junit5":               {"groovy.junit5"},
	"org.apache.groovy/groovy-test-junit6":               {"groovy.junit6"},
	"org.apache.groovy/groovy-toml":                      {"groovy.toml"},
	"org.apache.groovy/groovy-typecheckers":              {"groovy.typecheckers"},
	"org.apache.groovy/groovy-xml":                       {"groovy.xml"},
	"org.apache.groovy/groovy-yaml":                      {"groovy.yaml"},

	// Testing. The selenium-java jar is empty since 3.x; it pulls in
	// the other selenium-* jars. selenium-remote-driver has the json package up to
	// 3.x and the net package is in selenium-api since 4.0. mockserver-netty
	// pulls in mockserver-core.
	"io.rest-assured/rest-assured":                    {"io.restassured"},
	"io.rest-assured/rest-assured-common":             {"io.restassured.common"},
	"io.rest-assured/json-path":                       {"io.restassured.path.json"},
	"io.rest-assured/xml-path":                        {"io.restassured.path.xml"},
	"io.rest-assured/json-schema-validator":           {"io.restassured.module.jsv"},
	"io.rest-assured/spring-mock-mvc":                 {"io.restassured.module.mockmvc"},
	"org.wiremock/wiremock":                           {"com.github.tomakehurst.wiremock"},
	"org.wiremock/wiremock-standalone":                {"com.github.tomakehurst.wiremock"},
	"org.mock-server/mockserver-netty":                {"org.mockserver", "org.mockserver.cli", "org.mockserver.dashboard", "org.mockserver.integration", "org.mockserver.lifecycle", "org.mockserver.netty", "org.mockserver.closurecallback.websocketregistry.CallbackWebSocketServerHandler"},
	"org.mock-server/mockserver-core":                 {"org.mockserver", "org.mockserver.client.HttpClientConnectionErrorHandler", "org.mockserver.client.HttpClientHandler", "org.mockserver.client.HttpClientInitializer", "org.mockserver.client.NettyHttpClient", "org.mockserver.client.SocketCommunicationException", "org.mockserver.client.SocketConnectionException"},
	"org.mock-server/mockserver-client-java":          {"org.mockserver.client"},
	"org.seleniumhq.selenium/selenium-java":           {"org.openqa.selenium", "org.openqa.selenium.support", "com.thoughtworks.selenium", "org.openqa.selenium.chrome", "org.openqa.selenium.edge", "org.openqa.selenium.firefox", "org.openqa.selenium.ie", "org.openqa.selenium.opera", "org.openqa.selenium.safari", "org.openqa.selenium.io", "org.openqa.selenium.json", "org.openqa.selenium.net", "org.openqa.selenium.os", "org.openqa.selenium.remote"},
	"org.seleniumhq.selenium/selenium-api":            {"org.openqa.selenium", "com.thoughtworks.selenium", "org.openqa.selenium.net"},
	"org.seleniumhq.selenium/selenium-support":        {"org.openqa.selenium.support"},
	"org.seleniumhq.selenium/selenium-chrome-driver":  {"org.openqa.selenium.chrome"},
	"org.seleniumhq.selenium/selenium-edge-driver":    {"org.openqa.selenium.edge"},
	"org.seleniumhq.selenium/selenium-firefox-driver": {"org.openqa.selenium.firefox"},
	"org.seleniumhq.selenium/selenium-ie-driver":      {"org.openqa.selenium.ie"},
	"org.seleniumhq.selenium/selenium-opera-driver":   {"org.openqa.selenium.opera"},
	"org.seleniumhq.selenium/selenium-remote-driver":  {"org.openqa.selenium.io", "org.openqa.selenium.json", "org.openqa.selenium.net", "org.openqa.selenium.os", "org.openqa.selenium.remote"},
	"org.seleniumhq.selenium/selenium-json":           {"org.openqa.selenium.json"},
	"org.seleniumhq.selenium/selenium-safari-driver":  {"org.openqa.selenium.safari"},
	"org.seleniumhq.selenium/htmlunit-driver":         {"org.openqa.selenium.htmlunit"},
	"com.codeborne/phantomjsdriver":                   {"org.openqa.selenium.phantomjs"},
	"net.sourceforge.htmlunit/htmlunit":               {"com.gargoylesoftware.htmlunit"},
	"org.easytesting/fest-assert":                     {"org.fest.assertions"},
	"org.junit-pioneer/junit-pioneer":                 {"org.junitpioneer"},
	"org.jmockit/jmockit":                             {"mockit"},
	"pl.pragmatists/junitparams":                      {"junitparams"},
	"xmlunit/xmlunit":                                 {"org.custommonkey.xmlunit"},
	"it.ozimov/embedded-redis":                        {"redis.embedded"},
	"com.github.codemonstur/embedded-redis":           {"redis.embedded"},
}

// jsr305Types lists every top-level type in the jsr305 jar.
var jsr305Types = []string{
	"javax.annotation.CheckForNull",
	"javax.annotation.CheckForSigned",
	"javax.annotation.CheckReturnValue",
	"javax.annotation.Detainted",
	"javax.annotation.MatchesPattern",
	"javax.annotation.Nonnegative",
	"javax.annotation.Nonnull",
	"javax.annotation.Nullable",
	"javax.annotation.OverridingMethodsMustInvokeSuper",
	"javax.annotation.ParametersAreNonnullByDefault",
	"javax.annotation.ParametersAreNullableByDefault",
	"javax.annotation.PropertyKey",
	"javax.annotation.RegEx",
	"javax.annotation.Signed",
	"javax.annotation.Syntax",
	"javax.annotation.Tainted",
	"javax.annotation.Untainted",
	"javax.annotation.WillClose",
	"javax.annotation.WillCloseWhenClosed",
	"javax.annotation.WillNotClose",
	"javax.annotation.concurrent.GuardedBy",
	"javax.annotation.concurrent.Immutable",
	"javax.annotation.concurrent.NotThreadSafe",
	"javax.annotation.concurrent.ThreadSafe",
	"javax.annotation.meta.Exclusive",
	"javax.annotation.meta.Exhaustive",
	"javax.annotation.meta.TypeQualifier",
	"javax.annotation.meta.TypeQualifierDefault",
	"javax.annotation.meta.TypeQualifierNickname",
	"javax.annotation.meta.TypeQualifierValidator",
	"javax.annotation.meta.When",
}

// mavenRuntimeDeps is a set of Maven "groupId/artifactId" coordinates for
// dependencies that are loaded via runtime mechanisms (reflection, ServiceLoader,
// classpath scanning) rather than static imports. Static source analysis cannot
// detect their usage, so they are recognized as runtime-scoped to prevent
// false-positive unused-dependency reports.
var mavenRuntimeDeps = map[string]struct{}{
	// JDBC drivers — loaded via java.sql.DriverManager / ServiceLoader.
	"mysql/mysql-connector-java":           {},
	"mysql/mysql-connector-j":              {},
	"com.mysql/mysql-connector-j":          {},
	"org.postgresql/postgresql":            {},
	"com.h2database/h2":                    {},
	"org.mariadb.jdbc/mariadb-java-client": {},
	"com.oracle.database.jdbc/ojdbc6":      {},
	"com.oracle.database.jdbc/ojdbc8":      {},
	"com.oracle.database.jdbc/ojdbc10":     {},
	"com.oracle.database.jdbc/ojdbc11":     {},
	"com.oracle.database.jdbc/ojdbc17":     {},
	"com.microsoft.sqlserver/mssql-jdbc":   {},
	"org.xerial/sqlite-jdbc":               {},
	"com.amazon.redshift/redshift-jdbc42":  {},
	"org.hsqldb/hsqldb":                    {},
	"org.apache.derby/derby":               {},
	"com.ibm.db2/jcc":                      {},
	"org.firebirdsql.jdbc/jaybird":         {},
	"net.snowflake/snowflake-jdbc":         {},
	"com.clickhouse/clickhouse-jdbc":       {},
	"org.duckdb/duckdb_jdbc":               {},

	// Logging backends — loaded via SLF4J ServiceLoader / classpath binding.
	"ch.qos.logback/logback-classic":             {},
	"org.apache.logging.log4j/log4j-core":        {},
	"org.slf4j/slf4j-simple":                     {},
	"org.apache.logging.log4j/log4j-slf4j-impl":  {},
	"org.apache.logging.log4j/log4j-slf4j2-impl": {},

	// WebJars — served as classpath resources, never imported in Java source.
	"org.webjars/bootstrap":            {},
	"org.webjars/font-awesome":         {},
	"org.webjars/webjars-locator-lite": {},
	"org.webjars/webjars-locator-core": {},
	"org.webjars/jquery":               {},
	"org.webjars.npm/htmx.org":         {},
}

// buildMavenImportPaths generates candidate import path prefixes for a Maven PURL.
// It combines well-known overrides with heuristic candidates (groupId, groupId.artifactId).
func buildMavenImportPaths(parsed packageurl.PackageURL) []string {
	key := strings.ToLower(parsed.Namespace + "/" + parsed.Name)
	seen := make(map[string]struct{})
	var paths []string

	add := func(p string) {
		if p == "" {
			return
		}
		if _, ok := seen[p]; ok {
			return
		}
		seen[p] = struct{}{}
		paths = append(paths, p)
	}

	// 1. Well-known overrides take priority.
	for _, p := range mavenPackageOverrides[key] {
		add(p)
	}

	// 1b. Heuristic for unlisted Spring Boot starters: derive a prefix from
	// the starter suffix (e.g., "spring-boot-starter-data-jpa" →
	// "org.springframework.data.jpa"). This prevents all starters from
	// collapsing to the bare "org.springframework.boot" groupId (#295).
	if len(paths) == 0 &&
		strings.EqualFold(parsed.Namespace, "org.springframework.boot") &&
		strings.HasPrefix(strings.ToLower(parsed.Name), "spring-boot-starter-") {
		suffix := strings.TrimPrefix(strings.ToLower(parsed.Name), "spring-boot-starter-")
		if suffix != "" {
			candidate := "org.springframework." + strings.ReplaceAll(suffix, "-", ".")
			if isJavaDottedPackageSafe(candidate) {
				add(candidate)
			}
		}
	}

	// 2. groupId (namespace) — the most common convention.
	// Skip when the namespace contains characters invalid in Java package names
	// (e.g. "commons-io"), since such candidates can never match real imports.
	if isJavaDottedPackageSafe(parsed.Namespace) {
		add(parsed.Namespace)
	}

	// 3. groupId.artifactId — covers cases where the package mirrors the full coordinate.
	// Skip when namespace == name ignoring case (e.g. cglib/cglib or Cglib/cglib →
	// "cglib.cglib" is not a real package),
	// and skip when namespace or artifactId contains characters invalid in Java package names
	// (e.g. hyphens).
	if parsed.Namespace != "" && parsed.Name != "" &&
		!strings.EqualFold(parsed.Namespace, parsed.Name) &&
		isJavaDottedPackageSafe(parsed.Namespace) &&
		isJavaPackageSafe(parsed.Name) {
		add(parsed.Namespace + "." + parsed.Name)
	}

	if len(paths) == 0 {
		// Fallback to artifactId only when nothing else is available,
		// but only if it is a valid Java package segment.
		if isJavaPackageSafe(parsed.Name) {
			add(parsed.Name)
		}
	}

	return paths
}

// isJavaPackageSafe reports whether s is a valid Java package name segment.
// The first character must be a letter, underscore, or dollar sign; subsequent
// characters may also include digits.  Maven artifactIds often contain hyphens
// (e.g. "commons-lang3") or start with digits (e.g. "3scale") which are not
// valid in Java identifiers and would never match a real import statement.
func isJavaPackageSafe(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == '$' {
			continue
		}
		if i > 0 && r >= '0' && r <= '9' {
			continue
		}
		return false
	}
	return true
}

// isJavaDottedPackageSafe reports whether s is a valid dot-separated Java
// package prefix (e.g. "org.apache.commons").  Each segment between dots must
// satisfy isJavaPackageSafe.
func isJavaDottedPackageSafe(s string) bool {
	if s == "" {
		return false
	}
	for _, seg := range strings.Split(s, ".") {
		if !isJavaPackageSafe(seg) {
			return false
		}
	}
	return true
}

//go:build cgo

package diet

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	domaindiet "github.com/future-architect/uzomuzo-oss/internal/domain/diet"
	"github.com/future-architect/uzomuzo-oss/internal/infrastructure/treesitter"
)

// mavenCreditCases names classes from published jars and the artifacts that are
// credited when Java source imports them while every artifact below is declared.
var mavenCreditCases = []struct {
	class string
	// owners are the space-separated artifacts that contain the class, in some
	// version, or pull it in (starters, empty jars and mockserver-netty). For the
	// Groovy modules, groovy-all is left out where a module row is more specific.
	owners string
	// siblings are credited too although they do not contain the class, because
	// they match through a shared groupId (#547).
	siblings string
}{
	{class: "au.com.bytecode.opencsv.CSVReader", owners: "net.sf.opencsv/opencsv"},
	{class: "brave.Tracing", owners: "io.zipkin.brave/brave"},
	{class: "com.codahale.metrics.MetricRegistry", owners: "com.codahale.metrics/metrics-core io.dropwizard.metrics/metrics-core"},
	{class: "com.codahale.metrics.annotation.Gauge", owners: "io.dropwizard.metrics/metrics-annotation", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.caffeine.MetricsStatsCounter", owners: "io.dropwizard.metrics/metrics-caffeine", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.graphite.GraphiteReporter", owners: "io.dropwizard.metrics/metrics-graphite", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.health.HealthCheck", owners: "io.dropwizard.metrics/metrics-healthchecks", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.httpclient.InstrumentedHttpClients", owners: "io.dropwizard.metrics/metrics-httpclient", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.jdbi3.InstrumentedSqlLogger", owners: "io.dropwizard.metrics/metrics-jdbi3", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.jersey2.MetricsFeature", owners: "io.dropwizard.metrics/metrics-jersey2", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.jetty9.InstrumentedHandler", owners: "io.dropwizard.metrics/metrics-jetty9", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.jmx.JmxReporter", owners: "io.dropwizard.metrics/metrics-jmx", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.json.MetricsModule", owners: "io.dropwizard.metrics/metrics-json", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.jvm.ThreadDump", owners: "io.dropwizard.metrics/metrics-jvm", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.logback.InstrumentedAppender", owners: "io.dropwizard.metrics/metrics-logback", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.codahale.metrics.servlets.MetricsServlet", owners: "io.dropwizard.metrics/metrics-servlets", siblings: "com.codahale.metrics/metrics-core"},
	{class: "com.ctc.wstx.stax.WstxInputFactory", owners: "com.fasterxml.woodstox/woodstox-core"},
	{class: "com.drew.metadata.Metadata", owners: "com.drewnoakes/metadata-extractor"},
	{class: "com.fasterxml.jackson.annotation.JsonProperty", owners: "com.fasterxml.jackson.core/jackson-annotations"},
	{class: "com.fasterxml.jackson.databind.ObjectMapper", owners: "com.fasterxml.jackson.core/jackson-databind"},
	{class: "com.fasterxml.jackson.dataformat.csv.CsvMapper", owners: "com.fasterxml.jackson.dataformat/jackson-dataformat-csv"},
	{class: "com.fasterxml.jackson.dataformat.xml.XmlMapper", owners: "com.fasterxml.jackson.dataformat/jackson-dataformat-xml"},
	{class: "com.fasterxml.jackson.dataformat.yaml.YAMLFactory", owners: "com.fasterxml.jackson.dataformat/jackson-dataformat-yaml"},
	{class: "com.fasterxml.jackson.datatype.jsr310.JavaTimeModule", owners: "com.fasterxml.jackson.datatype/jackson-datatype-jsr310"},
	{class: "com.fasterxml.jackson.module.kotlin.KotlinModule", owners: "com.fasterxml.jackson.module/jackson-module-kotlin"},
	{class: "com.gargoylesoftware.htmlunit.WebClient", owners: "net.sourceforge.htmlunit/htmlunit"},
	{class: "com.github.benmanes.caffeine.cache.Caffeine", owners: "com.github.ben-manes.caffeine/caffeine"},
	{class: "com.github.benmanes.caffeine.guava.CaffeinatedGuava", owners: "com.github.ben-manes.caffeine/guava"},
	{class: "com.github.benmanes.caffeine.jcache.Expirable", owners: "com.github.ben-manes.caffeine/jcache"},
	{class: "com.github.difflib.DiffUtils", owners: "io.github.java-diff-utils/java-diff-utils"},
	{class: "com.github.tomakehurst.wiremock.WireMockServer", owners: "com.github.tomakehurst/wiremock-jre8 org.wiremock/wiremock org.wiremock/wiremock-standalone"},
	{class: "com.google.common.collect.ImmutableList", owners: "com.google.guava/guava"},
	{class: "com.google.gson.Gson", owners: "com.google.code.gson/gson"},
	{class: "com.google.i18n.phonenumbers.PhoneNumberUtil", owners: "com.googlecode.libphonenumber/libphonenumber"},
	{class: "com.ibatis.sqlmap.client.SqlMapClient", owners: "org.apache.ibatis/ibatis-sqlmap org.mybatis/mybatis"},
	{class: "com.ibm.wsdl.Constants", owners: "wsdl4j/wsdl4j"},
	{class: "com.jcraft.jsch.JSch", owners: "com.github.mwiede/jsch com.jcraft/jsch"},
	{class: "com.lowagie.text.Document", owners: "com.github.librepdf/openpdf com.lowagie/itext"},
	{class: "com.microsoft.aad.msal4j.ConfidentialClientApplication", owners: "com.microsoft.azure/msal4j"},
	{class: "com.microsoft.schemas.vml.STExt", owners: "org.apache.poi/ooxml-schemas org.apache.poi/poi-ooxml-full org.apache.poi/poi-ooxml-lite org.apache.poi/poi-ooxml-schemas"},
	{class: "com.mongodb.ConnectionString", owners: "org.mongodb/mongo-java-driver org.mongodb/mongodb-driver-core", siblings: "org.mongodb/mongodb-driver-legacy"},
	{class: "com.mongodb.MongoClient", owners: "org.mongodb/mongo-java-driver org.mongodb/mongodb-driver-legacy", siblings: "org.mongodb/mongodb-driver-core"},
	{class: "com.mongodb.client.MongoClient", owners: "org.mongodb/mongo-java-driver org.mongodb/mongodb-driver-sync"},
	{class: "com.mongodb.client.cursor.TimeoutMode", owners: "org.mongodb/mongodb-driver-core"},
	{class: "com.mongodb.client.gridfs.codecs.GridFSFileCodec", owners: "org.mongodb/mongo-java-driver org.mongodb/mongodb-driver-core"},
	{class: "com.mongodb.client.gridfs.model.GridFSFile", owners: "org.mongodb/mongo-java-driver org.mongodb/mongodb-driver-core"},
	{class: "com.mongodb.client.model.Filters", owners: "org.mongodb/mongo-java-driver org.mongodb/mongodb-driver-core"},
	{class: "com.mongodb.client.result.DeleteResult", owners: "org.mongodb/mongo-java-driver org.mongodb/mongodb-driver-core"},
	{class: "com.mongodb.reactivestreams.client.MongoClient", owners: "org.mongodb/mongodb-driver-reactivestreams"},
	{class: "com.netflix.appinfo.LeaseInfo", owners: "com.netflix.eureka/eureka-client"},
	{class: "com.netflix.discovery.EurekaClient", owners: "com.netflix.eureka/eureka-client"},
	{class: "com.newrelic.api.agent.NewRelic", owners: "com.newrelic.agent.java/newrelic-api"},
	{class: "com.opensymphony.xwork2.ActionSupport", owners: "org.apache.struts.xwork/xwork-core org.apache.struts/struts2-core"},
	{class: "com.squareup.moshi.Moshi", owners: "com.squareup.moshi/moshi"},
	{class: "com.sun.jna.Native", owners: "net.java.dev.jna/jna"},
	{class: "com.sun.jna.Platform", owners: "net.java.dev.jna/jna"},
	{class: "com.sun.jna.platform.win32.User32", owners: "net.java.dev.jna/jna-platform"},
	{class: "edu.umd.cs.findbugs.annotations.SuppressFBWarnings", owners: "com.github.spotbugs/spotbugs-annotations com.google.code.findbugs/annotations"},
	{class: "feign.Feign", owners: "io.github.openfeign/feign-core"},
	{class: "feign.form.FormData", owners: "io.github.openfeign.form/feign-form"},
	{class: "feign.form.spring.SpringFormEncoder", owners: "io.github.openfeign.form/feign-form-spring"},
	{class: "feign.gson.GsonDecoder", owners: "io.github.openfeign/feign-gson"},
	{class: "feign.httpclient.ApacheHttpClient", owners: "io.github.openfeign/feign-httpclient"},
	{class: "feign.jackson.JacksonDecoder", owners: "io.github.openfeign/feign-jackson"},
	{class: "feign.okhttp.OkHttpClient", owners: "io.github.openfeign/feign-okhttp"},
	{class: "feign.slf4j.Slf4jLogger", owners: "io.github.openfeign/feign-slf4j"},
	{class: "freemarker.template.Configuration", owners: "org.freemarker/freemarker"},
	{class: "gnu.trove.Version", owners: "net.sf.trove4j/trove4j"},
	{class: "graphql.GraphQL", owners: "com.graphql-java/graphql-java"},
	{class: "graphql.Scalars", owners: "com.graphql-java/graphql-java"},
	{class: "graphql.kickstart.tools.GenericType", owners: "com.graphql-java-kickstart/graphql-java-tools"},
	{class: "graphql.scalars.ExtendedScalars", owners: "com.graphql-java/graphql-java-extended-scalars"},
	{class: "groovy.ant.AntBuilder", owners: "org.apache.groovy/groovy-ant"},
	{class: "groovy.cli.commons.OptionAccessor", owners: "org.apache.groovy/groovy-cli-commons"},
	{class: "groovy.cli.picocli.OptionAccessor", owners: "org.apache.groovy/groovy-cli-picocli"},
	{class: "groovy.console.ui.AstBrowser", owners: "org.apache.groovy/groovy-console"},
	{class: "groovy.contracts.Ensures", owners: "org.apache.groovy/groovy-contracts"},
	{class: "groovy.csv.CsvSlurper", owners: "org.apache.groovy/groovy-csv"},
	{class: "groovy.ginq.transform.GQ", owners: "org.apache.groovy/groovy-ginq"},
	{class: "groovy.grape.ivy.GrapeIvy", owners: "org.apache.groovy/groovy-grape-ivy"},
	{class: "groovy.grape.maven.GrapeMaven", owners: "org.apache.groovy/groovy-grape-maven"},
	{class: "groovy.http.Body", owners: "org.apache.groovy/groovy-http-builder"},
	{class: "groovy.jmx.GroovyMBean", owners: "org.apache.groovy/groovy-jmx"},
	{class: "groovy.json.JsonSlurper", owners: "org.apache.groovy/groovy-json org.codehaus.groovy/groovy-all org.codehaus.groovy/groovy-json"},
	{class: "groovy.junit5.plugin.JUnit5Runner", owners: "org.apache.groovy/groovy-test-junit5"},
	{class: "groovy.junit6.plugin.ExpectedToFail", owners: "org.apache.groovy/groovy-test-junit6"},
	{class: "groovy.lang.Closure", owners: "org.apache.groovy/groovy org.codehaus.groovy/groovy org.codehaus.groovy/groovy-all"},
	{class: "groovy.markdown.MarkdownSlurper", owners: "org.apache.groovy/groovy-markdown"},
	{class: "groovy.servlet.GroovyServlet", owners: "org.apache.groovy/groovy-servlet"},
	{class: "groovy.sql.DataSet", owners: "org.apache.groovy/groovy-sql"},
	{class: "groovy.swing.SwingBuilder", owners: "org.apache.groovy/groovy-swing"},
	{class: "groovy.test.GroovyAssert", owners: "org.apache.groovy/groovy-test"},
	{class: "groovy.text.SimpleTemplateEngine", owners: "org.apache.groovy/groovy-templates"},
	{class: "groovy.toml.TomlSlurper", owners: "org.apache.groovy/groovy-toml"},
	{class: "groovy.typecheckers.FormatStringChecker", owners: "org.apache.groovy/groovy-typecheckers"},
	{class: "groovy.util.XmlNodePrinter", owners: "org.codehaus.groovy/groovy-all org.codehaus.groovy/groovy-xml"},
	{class: "groovy.util.XmlParser", owners: "org.codehaus.groovy/groovy-all org.codehaus.groovy/groovy-xml"},
	{class: "groovy.util.XmlSlurper", owners: "org.codehaus.groovy/groovy-all org.codehaus.groovy/groovy-xml"},
	{class: "groovy.util.slurpersupport.GPathResult", owners: "org.codehaus.groovy/groovy-all org.codehaus.groovy/groovy-xml"},
	{class: "groovy.xml.MarkupBuilder", owners: "org.apache.groovy/groovy-xml org.codehaus.groovy/groovy-all org.codehaus.groovy/groovy-xml"},
	{class: "groovy.xml.QName", owners: "org.codehaus.groovy/groovy org.codehaus.groovy/groovy-all"},
	{class: "groovy.yaml.YamlSlurper", owners: "org.apache.groovy/groovy-yaml"},
	{class: "io.github.bucket4j.Bucket", owners: "com.bucket4j/bucket4j-core"},
	{class: "io.reactivex.Observable", owners: "io.reactivex.rxjava2/rxjava", siblings: "io.reactivex/rxjava io.reactivex/rxjava-reactive-streams"},
	{class: "io.reactivex.rxjava3.core.Observable", owners: "io.reactivex.rxjava3/rxjava"},
	{class: "io.restassured.RestAssured", owners: "io.rest-assured/rest-assured"},
	{class: "io.restassured.common.mapper.TypeRef", owners: "io.rest-assured/rest-assured-common"},
	{class: "io.restassured.module.jsv.JsonSchemaValidator", owners: "io.rest-assured/json-schema-validator"},
	{class: "io.restassured.module.mockmvc.RestAssuredMockMvc", owners: "io.rest-assured/spring-mock-mvc"},
	{class: "io.restassured.path.json.JsonPath", owners: "io.rest-assured/json-path"},
	{class: "io.restassured.path.xml.XmlPath", owners: "io.rest-assured/xml-path"},
	{class: "io.swagger.annotations.Api", owners: "io.swagger/swagger-annotations"},
	{class: "io.swagger.v3.core.util.Json", owners: "io.swagger.core.v3/swagger-core io.swagger.core.v3/swagger-core-jakarta", siblings: "io.swagger/swagger-annotations"},
	{class: "io.swagger.v3.oas.annotations.Operation", owners: "io.swagger.core.v3/swagger-annotations io.swagger.core.v3/swagger-annotations-jakarta", siblings: "io.swagger/swagger-annotations"},
	{class: "io.swagger.v3.oas.models.OpenAPI", owners: "io.swagger.core.v3/swagger-models io.swagger.core.v3/swagger-models-jakarta", siblings: "io.swagger/swagger-annotations"},
	{class: "jakarta.mail.Message", owners: "org.springframework.boot/spring-boot-starter-mail"},
	{class: "jakarta.persistence.Entity", owners: "org.springframework.boot/spring-boot-starter-data-jpa"},
	{class: "jakarta.validation.Valid", owners: "org.springframework.boot/spring-boot-starter-validation"},
	{class: "javassist.ClassPool", owners: "org.javassist/javassist"},
	{class: "javax.annotation.Nonnull", owners: "com.google.code.findbugs/annotations com.google.code.findbugs/jsr305", siblings: "javax.annotation/javax.annotation-api"},
	{class: "javax.annotation.PostConstruct", owners: "javax.annotation/javax.annotation-api"},
	{class: "javax.annotation.concurrent.GuardedBy", owners: "com.google.code.findbugs/annotations com.google.code.findbugs/jsr305", siblings: "javax.annotation/javax.annotation-api"},
	{class: "javax.inject.Inject", owners: "javax.inject/javax.inject"},
	{class: "javax.mail.Session", owners: "com.sun.mail/javax.mail javax.mail/mail org.springframework.boot/spring-boot-starter-mail"},
	{class: "javax.mail.Transport", owners: "com.sun.mail/javax.mail javax.mail/mail org.springframework.boot/spring-boot-starter-mail"},
	{class: "javax.persistence.Entity", owners: "org.springframework.boot/spring-boot-starter-data-jpa"},
	{class: "javax.servlet.Filter", owners: "javax.servlet/javax.servlet-api"},
	{class: "javax.validation.Valid", owners: "org.springframework.boot/spring-boot-starter-validation"},
	{class: "javax.wsdl.Definition", owners: "wsdl4j/wsdl4j", siblings: "javax/javaee-api"},
	{class: "joptsimple.OptionSet", owners: "net.sf.jopt-simple/jopt-simple"},
	{class: "junit.framework.Test", owners: "junit/junit"},
	{class: "junitparams.NullType", owners: "pl.pragmatists/JUnitParams"},
	{class: "jxl.Workbook", owners: "net.sourceforge.jexcelapi/jxl"},
	{class: "kong.unirest.Body", owners: "com.konghq/unirest-java"},
	{class: "liquibase.Liquibase", owners: "org.liquibase/liquibase-core"},
	{class: "lombok.Data", owners: "org.projectlombok/lombok"},
	{class: "mockit.Expectations", owners: "org.jmockit/jmockit"},
	{class: "mockwebserver3.Dispatcher", owners: "com.squareup.okhttp3/mockwebserver3"},
	{class: "net.rubyeye.xmemcached.Counter", owners: "com.googlecode.xmemcached/xmemcached"},
	{class: "net.sf.cglib.core.Block", owners: "cglib/cglib"},
	{class: "net.sf.json.JSONObject", owners: "net.sf.json-lib/json-lib"},
	{class: "net.sf.jsqlparser.JSQLParserException", owners: "com.github.jsqlparser/jsqlparser"},
	{class: "okhttp3.JavaNetAuthenticator", owners: "com.squareup.okhttp3/okhttp-urlconnection"},
	{class: "okhttp3.JavaNetCookieJar", owners: "com.squareup.okhttp3/okhttp-urlconnection"},
	{class: "okhttp3.OkHttpClient", owners: "com.squareup.okhttp3/okhttp com.squareup.okhttp3/okhttp-jvm"},
	{class: "okhttp3.logging.HttpLoggingInterceptor", owners: "com.squareup.okhttp3/logging-interceptor"},
	{class: "okhttp3.mockwebserver.MockWebServer", owners: "com.squareup.okhttp3/mockwebserver"},
	{class: "okhttp3.sse.EventSource", owners: "com.squareup.okhttp3/okhttp-sse"},
	{class: "okhttp3.tls.Certificates", owners: "com.squareup.okhttp3/okhttp-tls"},
	{class: "okio.Okio", owners: "com.squareup.okio/okio com.squareup.okio/okio-jvm"},
	{class: "org.antlr.v4.runtime.Lexer", owners: "org.antlr/antlr4-runtime"},
	{class: "org.aopalliance.intercept.MethodInterceptor", owners: "aopalliance/aopalliance"},
	{class: "org.apache.axis.client.Call", owners: "axis/axis"},
	{class: "org.apache.commons.beanutils.BeanUtils", owners: "commons-beanutils/commons-beanutils"},
	{class: "org.apache.commons.cli.CommandLine", owners: "commons-cli/commons-cli", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.codec.binary.Base64", owners: "commons-codec/commons-codec"},
	{class: "org.apache.commons.collections.CollectionUtils", owners: "commons-collections/commons-collections"},
	{class: "org.apache.commons.configuration.Configuration", owners: "commons-configuration/commons-configuration", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.dbcp.BasicDataSource", owners: "commons-dbcp/commons-dbcp", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.dbutils.QueryRunner", owners: "commons-dbutils/commons-dbutils", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.digester.Digester", owners: "commons-digester/commons-digester", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.fileupload.FileItem", owners: "commons-fileupload/commons-fileupload", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.httpclient.HttpClient", owners: "commons-httpclient/commons-httpclient", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.io.FileUtils", owners: "commons-io/commons-io"},
	{class: "org.apache.commons.lang.StringUtils", owners: "commons-lang/commons-lang", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.lang3.StringUtils", owners: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.logging.LogFactory", owners: "commons-logging/commons-logging"},
	{class: "org.apache.commons.net.ftp.FTPClient", owners: "commons-net/commons-net", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.pool.ObjectPool", owners: "commons-pool/commons-pool", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.commons.validator.GenericValidator", owners: "commons-validator/commons-validator", siblings: "org.apache.commons/commons-lang3"},
	{class: "org.apache.fontbox.EncodedFont", owners: "org.apache.pdfbox/fontbox"},
	{class: "org.apache.hc.client5.http.cache.Resource", owners: "org.apache.httpcomponents.client5/httpclient5-cache"},
	{class: "org.apache.hc.client5.http.classic.HttpClient", owners: "org.apache.httpcomponents.client5/httpclient5"},
	{class: "org.apache.hc.client5.http.fluent.Form", owners: "org.apache.httpcomponents.client5/httpclient5-fluent"},
	{class: "org.apache.hc.client5.http.impl.cache.HttpCache", owners: "org.apache.httpcomponents.client5/httpclient5-cache"},
	{class: "org.apache.hc.core5.http.HttpEntity", owners: "org.apache.httpcomponents.core5/httpcore5"},
	{class: "org.apache.hc.core5.http2.H2Error", owners: "org.apache.httpcomponents.core5/httpcore5-h2"},
	{class: "org.apache.http.HttpEntity", owners: "org.apache.httpcomponents/httpcore"},
	{class: "org.apache.http.auth.AuthScope", owners: "org.apache.httpcomponents/httpclient"},
	{class: "org.apache.http.client.HttpClient", owners: "org.apache.httpcomponents/httpclient"},
	{class: "org.apache.http.client.cache.Resource", owners: "org.apache.httpcomponents/httpclient-cache"},
	{class: "org.apache.http.client.fluent.Form", owners: "org.apache.httpcomponents/fluent-hc"},
	{class: "org.apache.http.conn.ssl.SSLConnectionSocketFactory", owners: "org.apache.httpcomponents/httpclient"},
	{class: "org.apache.http.cookie.Cookie", owners: "org.apache.httpcomponents/httpclient"},
	{class: "org.apache.http.entity.mime.Header", owners: "org.apache.httpcomponents/httpmime"},
	{class: "org.apache.http.impl.auth.NTLMEngine", owners: "org.apache.httpcomponents/httpclient"},
	{class: "org.apache.http.impl.client.HttpClients", owners: "org.apache.httpcomponents/httpclient"},
	{class: "org.apache.http.impl.client.cache.IOUtils", owners: "org.apache.httpcomponents/httpclient-cache"},
	{class: "org.apache.http.impl.conn.Wire", owners: "org.apache.httpcomponents/httpclient"},
	{class: "org.apache.http.impl.cookie.DateUtils", owners: "org.apache.httpcomponents/httpclient"},
	{class: "org.apache.http.impl.execchain.RetryExec", owners: "org.apache.httpcomponents/httpclient"},
	{class: "org.apache.http.impl.nio.SSLContextUtils", owners: "org.apache.httpcomponents/httpcore-nio"},
	{class: "org.apache.http.impl.nio.client.ParamConfig", owners: "org.apache.httpcomponents/httpasyncclient"},
	{class: "org.apache.http.impl.nio.conn.Wire", owners: "org.apache.httpcomponents/httpasyncclient"},
	{class: "org.apache.http.nio.IOControl", owners: "org.apache.httpcomponents/httpcore-nio"},
	{class: "org.apache.http.nio.client.HttpAsyncClient", owners: "org.apache.httpcomponents/httpasyncclient"},
	{class: "org.apache.http.nio.conn.ClientAsyncConnection", owners: "org.apache.httpcomponents/httpasyncclient"},
	{class: "org.apache.ibatis.annotations.Mapper", owners: "org.mybatis/mybatis", siblings: "org.apache.ibatis/ibatis-sqlmap"},
	{class: "org.apache.log4j.Logger", owners: "ch.qos.reload4j/reload4j log4j/log4j org.apache.logging.log4j/log4j-1.2-api"},
	{class: "org.apache.logging.log4j.LogManager", owners: "org.apache.logging.log4j/log4j-api", siblings: "org.apache.logging.log4j/log4j-1.2-api"},
	{class: "org.apache.oro.text.regex.Pattern", owners: "oro/oro"},
	{class: "org.apache.struts.action.ActionForm", owners: "org.apache.struts/struts-core", siblings: "org.apache.struts/struts2-convention-plugin org.apache.struts/struts2-core org.apache.struts/struts2-json-plugin org.apache.struts/struts2-rest-plugin"},
	{class: "org.apache.struts2.ServletActionContext", owners: "org.apache.struts/struts2-core"},
	{class: "org.apache.struts2.convention.StringTools", owners: "org.apache.struts/struts2-convention-plugin"},
	{class: "org.apache.struts2.json.JSONUtil", owners: "org.apache.struts/struts2-json-plugin"},
	{class: "org.apache.struts2.rest.HttpHeaders", owners: "org.apache.struts/struts2-rest-plugin"},
	{class: "org.apache.tools.ant.Task", owners: "org.apache.ant/ant"},
	{class: "org.apache.tools.ant.launch.Launcher", owners: "org.apache.ant/ant-launcher"},
	{class: "org.apache.tools.zip.ZipEntry", owners: "org.apache.ant/ant"},
	{class: "org.apache.velocity.Template", owners: "org.apache.velocity/velocity-engine-core velocity/velocity"},
	{class: "org.apache.velocity.VelocityContext", owners: "org.apache.velocity/velocity-engine-core velocity/velocity"},
	{class: "org.apache.xerces.parsers.SAXParser", owners: "xerces/xercesImpl"},
	{class: "org.apache.xml.security.signature.XMLSignature", owners: "org.apache.santuario/xmlsec"},
	{class: "org.apache.xml.serialize.Method", owners: "xerces/xercesImpl"},
	{class: "org.aspectj.lang.annotation.Aspect", owners: "org.springframework.boot/spring-boot-starter-aop"},
	{class: "org.bson.Document", owners: "org.mongodb/bson org.mongodb/mongo-java-driver"},
	{class: "org.bson.codecs.record.RecordCodec", owners: "org.mongodb/bson-record-codec"},
	{class: "org.codehaus.groovy.control.CompilerConfiguration", owners: "org.apache.groovy/groovy org.codehaus.groovy/groovy org.codehaus.groovy/groovy-all", siblings: "org.codehaus.groovy/groovy-json org.codehaus.groovy/groovy-xml"},
	{class: "org.codehaus.groovy.groovydoc.GroovyDoc", owners: "org.apache.groovy/groovy-groovydoc org.codehaus.groovy/groovy-all", siblings: "org.codehaus.groovy/groovy org.codehaus.groovy/groovy-json org.codehaus.groovy/groovy-xml"},
	{class: "org.codehaus.groovy.jsr223.GroovyScriptEngineImpl", owners: "org.apache.groovy/groovy-jsr223 org.codehaus.groovy/groovy-all", siblings: "org.codehaus.groovy/groovy org.codehaus.groovy/groovy-json org.codehaus.groovy/groovy-xml"},
	{class: "org.codehaus.groovy.macro.runtime.Macro", owners: "org.apache.groovy/groovy-macro", siblings: "org.codehaus.groovy/groovy org.codehaus.groovy/groovy-all org.codehaus.groovy/groovy-json org.codehaus.groovy/groovy-xml"},
	{class: "org.codehaus.stax2.XMLInputFactory2", owners: "org.codehaus.woodstox/stax2-api"},
	{class: "org.custommonkey.xmlunit.XMLAssert", owners: "xmlunit/xmlunit"},
	{class: "org.dom4j.Document", owners: "dom4j/dom4j org.dom4j/dom4j"},
	{class: "org.dozer.Mapper", owners: "net.sf.dozer/dozer"},
	{class: "org.fest.assertions.Assertions", owners: "org.easytesting/fest-assert"},
	{class: "org.hibernate.Session", owners: "org.hibernate.orm/hibernate-core org.hibernate/hibernate-core"},
	{class: "org.hibernate.annotations.common.reflection.ReflectionManager", owners: "org.hibernate.common/hibernate-commons-annotations", siblings: "org.hibernate/hibernate-core"},
	{class: "org.hibernate.cache.jcache.JCacheHelper", owners: "org.hibernate.orm/hibernate-jcache", siblings: "org.hibernate/hibernate-core"},
	{class: "org.hibernate.community.dialect.SQLiteDialect", owners: "org.hibernate.orm/hibernate-community-dialects", siblings: "org.hibernate/hibernate-core"},
	{class: "org.hibernate.envers.Audited", owners: "org.hibernate.orm/hibernate-envers", siblings: "org.hibernate/hibernate-core"},
	{class: "org.hibernate.spatial.Spatial", owners: "org.hibernate.orm/hibernate-spatial", siblings: "org.hibernate/hibernate-core"},
	{class: "org.hibernate.validator.constraints.Length", owners: "org.hibernate.validator/hibernate-validator"},
	{class: "org.java_websocket.client.WebSocketClient", owners: "org.java-websocket/Java-WebSocket"},
	{class: "org.jaxen.XPath", owners: "jaxen/jaxen"},
	{class: "org.jdom2.Element", owners: "org.jdom/jdom2"},
	{class: "org.joda.time.DateTime", owners: "joda-time/joda-time"},
	{class: "org.joda.time.contrib.jsptag.FormatTag", owners: "joda-time/joda-time-jsptags"},
	{class: "org.jose4j.jwt.JwtClaims", owners: "org.bitbucket.b_c/jose4j"},
	{class: "org.json.JSONObject", owners: "org.json/json"},
	{class: "org.json.simple.JSONObject", owners: "com.googlecode.json-simple/json-simple", siblings: "org.json/json"},
	{class: "org.junit.Test", owners: "junit/junit"},
	{class: "org.junitpioneer.jupiter.DefaultLocale", owners: "org.junit-pioneer/junit-pioneer"},
	{class: "org.kohsuke.args4j.Option", owners: "args4j/args4j"},
	{class: "org.mockserver.cli.Main", owners: "org.mock-server/mockserver-netty"},
	{class: "org.mockserver.client.MockServerClient", owners: "org.mock-server/mockserver-client-java"},
	{class: "org.mockserver.client.NettyHttpClient", owners: "org.mock-server/mockserver-core"},
	{class: "org.mockserver.closurecallback.websocketregistry.CallbackWebSocketServerHandler", owners: "org.mock-server/mockserver-netty"},
	{class: "org.mockserver.dashboard.DashboardHandler", owners: "org.mock-server/mockserver-netty"},
	{class: "org.mockserver.integration.ClientAndServer", owners: "org.mock-server/mockserver-netty"},
	{class: "org.mockserver.lifecycle.LifeCycle", owners: "org.mock-server/mockserver-netty"},
	{class: "org.mockserver.model.HttpRequest", owners: "org.mock-server/mockserver-core org.mock-server/mockserver-netty"},
	{class: "org.mockserver.netty.MockServer", owners: "org.mock-server/mockserver-netty"},
	{class: "org.mozilla.javascript.Context", owners: "org.mozilla/rhino"},
	{class: "org.mozilla.universalchardet.Constants", owners: "com.github.albfernandez/juniversalchardet com.googlecode.juniversalchardet/juniversalchardet", siblings: "org.mozilla/rhino"},
	{class: "org.mybatis.dynamic.sql.SqlBuilder", owners: "org.mybatis.dynamic-sql/mybatis-dynamic-sql", siblings: "org.mybatis/mybatis org.mybatis/mybatis-spring"},
	{class: "org.mybatis.spring.SqlSessionTemplate", owners: "org.mybatis/mybatis-spring", siblings: "org.mybatis/mybatis"},
	{class: "org.objectweb.asm.ClassVisitor", owners: "org.ow2.asm/asm"},
	{class: "org.objectweb.asm.commons.Method", owners: "org.ow2.asm/asm-commons"},
	{class: "org.objectweb.asm.tree.Util", owners: "org.ow2.asm/asm-tree"},
	{class: "org.objectweb.asm.tree.analysis.Analyzer", owners: "org.ow2.asm/asm-analysis"},
	{class: "org.objectweb.asm.util.Printer", owners: "org.ow2.asm/asm-util"},
	{class: "org.openqa.selenium.WebDriver", owners: "org.seleniumhq.selenium/selenium-api org.seleniumhq.selenium/selenium-java"},
	{class: "org.openqa.selenium.chrome.ChromeDriver", owners: "org.seleniumhq.selenium/selenium-chrome-driver org.seleniumhq.selenium/selenium-java"},
	{class: "org.openqa.selenium.edge.EdgeDriver", owners: "org.seleniumhq.selenium/selenium-edge-driver org.seleniumhq.selenium/selenium-java"},
	{class: "org.openqa.selenium.firefox.FirefoxDriver", owners: "org.seleniumhq.selenium/selenium-firefox-driver org.seleniumhq.selenium/selenium-java"},
	{class: "org.openqa.selenium.htmlunit.HtmlUnitDriver", owners: "org.seleniumhq.selenium/htmlunit-driver"},
	{class: "org.openqa.selenium.ie.InternetExplorerDriver", owners: "org.seleniumhq.selenium/selenium-ie-driver org.seleniumhq.selenium/selenium-java"},
	{class: "org.openqa.selenium.io.TemporaryFilesystem", owners: "org.seleniumhq.selenium/selenium-java org.seleniumhq.selenium/selenium-remote-driver"},
	{class: "org.openqa.selenium.json.Json", owners: "org.seleniumhq.selenium/selenium-java org.seleniumhq.selenium/selenium-json org.seleniumhq.selenium/selenium-remote-driver"},
	{class: "org.openqa.selenium.net.PortProber", owners: "org.seleniumhq.selenium/selenium-api org.seleniumhq.selenium/selenium-java org.seleniumhq.selenium/selenium-remote-driver"},
	{class: "org.openqa.selenium.opera.OperaDriver", owners: "org.seleniumhq.selenium/selenium-java org.seleniumhq.selenium/selenium-opera-driver"},
	{class: "org.openqa.selenium.os.CommandLine", owners: "org.seleniumhq.selenium/selenium-java org.seleniumhq.selenium/selenium-remote-driver"},
	{class: "org.openqa.selenium.phantomjs.PhantomJSDriver", owners: "com.codeborne/phantomjsdriver"},
	{class: "org.openqa.selenium.remote.RemoteWebDriver", owners: "org.seleniumhq.selenium/selenium-java org.seleniumhq.selenium/selenium-remote-driver"},
	{class: "org.openqa.selenium.safari.SafariDriver", owners: "org.seleniumhq.selenium/selenium-java org.seleniumhq.selenium/selenium-safari-driver"},
	{class: "org.openqa.selenium.support.ui.WebDriverWait", owners: "org.seleniumhq.selenium/selenium-java org.seleniumhq.selenium/selenium-support"},
	{class: "org.openxmlformats.schemas.drawingml.x2006.chart.CTTx", owners: "org.apache.poi/ooxml-schemas org.apache.poi/poi-ooxml-full org.apache.poi/poi-ooxml-lite org.apache.poi/poi-ooxml-schemas"},
	{class: "org.owasp.html.PolicyFactory", owners: "com.googlecode.owasp-java-html-sanitizer/owasp-java-html-sanitizer"},
	{class: "org.quartz.Job", owners: "org.quartz-scheduler/quartz"},
	{class: "org.slf4j.Logger", owners: "org.springframework.boot/spring-boot-starter-logging"},
	{class: "org.springframework.amqp.core.Queue", owners: "org.springframework.boot/spring-boot-starter-amqp"},
	{class: "org.springframework.aop.support.AopUtils", owners: "org.springframework.boot/spring-boot-starter-aop org.springframework/spring-aop"},
	{class: "org.springframework.batch.core.Job", owners: "org.springframework.boot/spring-boot-starter-batch"},
	{class: "org.springframework.beans.factory.annotation.Autowired", owners: "org.springframework/spring-beans"},
	{class: "org.springframework.boot.actuate.health.HealthIndicator", owners: "org.springframework.boot/spring-boot-starter-actuator"},
	{class: "org.springframework.boot.test.context.SpringBootTest", owners: "org.springframework.boot/spring-boot-starter-test"},
	{class: "org.springframework.boot.web.servlet.FilterRegistrationBean", owners: "org.springframework.boot/spring-boot-starter-web"},
	{class: "org.springframework.cache.annotation.Cacheable", owners: "org.springframework.boot/spring-boot-starter-cache"},
	{class: "org.springframework.context.ApplicationContext", owners: "org.springframework/spring-context"},
	{class: "org.springframework.core.Ordered", owners: "org.springframework/spring-core"},
	{class: "org.springframework.data.jpa.repository.JpaRepository", owners: "org.springframework.boot/spring-boot-starter-data-jpa"},
	{class: "org.springframework.data.mongodb.core.MongoTemplate", owners: "org.springframework.boot/spring-boot-starter-data-mongodb"},
	{class: "org.springframework.data.redis.core.RedisTemplate", owners: "org.springframework.boot/spring-boot-starter-data-redis"},
	{class: "org.springframework.jdbc.core.JdbcTemplate", owners: "org.springframework.boot/spring-boot-starter-jdbc org.springframework/spring-jdbc"},
	{class: "org.springframework.mail.MailSender", owners: "org.springframework.boot/spring-boot-starter-mail"},
	{class: "org.springframework.orm.ObjectRetrievalFailureException", owners: "org.springframework/spring-orm"},
	{class: "org.springframework.security.core.Authentication", owners: "org.springframework.boot/spring-boot-starter-security org.springframework.security/spring-security-core"},
	{class: "org.springframework.test.context.ContextConfiguration", owners: "org.springframework.boot/spring-boot-starter-test org.springframework/spring-test"},
	{class: "org.springframework.transaction.annotation.Transactional", owners: "org.springframework/spring-tx"},
	{class: "org.springframework.util.StringUtils", owners: "org.springframework/spring-core"},
	{class: "org.springframework.web.client.RestTemplate", owners: "org.springframework.boot/spring-boot-starter-web org.springframework/spring-web"},
	{class: "org.springframework.web.reactive.function.client.WebClient", owners: "org.springframework.boot/spring-boot-starter-webflux"},
	{class: "org.springframework.web.servlet.ModelAndView", owners: "org.springframework/spring-webmvc"},
	{class: "org.springframework.web.socket.WebSocketHandler", owners: "org.springframework.boot/spring-boot-starter-websocket"},
	{class: "org.stringtemplate.v4.STGroup", owners: "org.antlr/ST4"},
	{class: "org.supercsv.io.CsvBeanReader", owners: "net.sf.supercsv/super-csv"},
	{class: "org.thymeleaf.TemplateEngine", owners: "org.springframework.boot/spring-boot-starter-thymeleaf"},
	{class: "oshi.SystemInfo", owners: "com.github.oshi/oshi-core"},
	{class: "picocli.CommandLine", owners: "info.picocli/picocli"},
	{class: "reactor.adapter.JdkFlowAdapter", owners: "io.projectreactor/reactor-core"},
	{class: "reactor.bool.BooleanUtils", owners: "io.projectreactor.addons/reactor-extra"},
	{class: "reactor.cache.CacheMono", owners: "io.projectreactor.addons/reactor-extra"},
	{class: "reactor.core.publisher.Mono", owners: "io.projectreactor/reactor-core"},
	{class: "reactor.function.Consumer3", owners: "io.projectreactor.addons/reactor-extra"},
	{class: "reactor.kafka.sender.KafkaSender", owners: "io.projectreactor.kafka/reactor-kafka"},
	{class: "reactor.math.MathFlux", owners: "io.projectreactor.addons/reactor-extra"},
	{class: "reactor.netty.http.client.HttpClient", owners: "io.projectreactor.netty/reactor-netty io.projectreactor.netty/reactor-netty-http"},
	{class: "reactor.netty.resources.ConnectionProvider", owners: "io.projectreactor.netty/reactor-netty io.projectreactor.netty/reactor-netty-core"},
	{class: "reactor.retry.Retry", owners: "io.projectreactor.addons/reactor-extra"},
	{class: "reactor.scheduler.clock.SchedulerClock", owners: "io.projectreactor.addons/reactor-extra"},
	{class: "reactor.test.StepVerifier", owners: "io.projectreactor/reactor-test"},
	{class: "reactor.util.context.Context", owners: "io.projectreactor/reactor-core"},
	{class: "redis.embedded.RedisServer", owners: "com.github.codemonstur/embedded-redis it.ozimov/embedded-redis"},
	{class: "retrofit2.Retrofit", owners: "com.squareup.retrofit2/retrofit"},
	{class: "retrofit2.converter.gson.GsonConverterFactory", owners: "com.squareup.retrofit2/converter-gson"},
	{class: "retrofit2.converter.jackson.JacksonConverterFactory", owners: "com.squareup.retrofit2/converter-jackson"},
	{class: "retrofit2.converter.scalars.ScalarsConverterFactory", owners: "com.squareup.retrofit2/converter-scalars"},
	{class: "rx.Observable", owners: "io.reactivex/rxjava"},
	{class: "rx.RxReactiveStreams", owners: "io.reactivex/rxjava-reactive-streams"},
	{class: "rx.internal.reactivestreams.PublisherAdapter", owners: "io.reactivex/rxjava-reactive-streams"},
	{class: "scala.App", owners: "org.scala-lang/scala-library"},
	{class: "scala.reflect.api.Types", owners: "org.scala-lang/scala-reflect"},
	{class: "springfox.documentation.swagger2.annotations.EnableSwagger2", owners: "io.springfox/springfox-swagger2"},
}

// mavenCreditPURLs returns every artifact named in mavenCreditCases, sorted.
func mavenCreditPURLs() []string {
	var purls []string
	for _, c := range mavenCreditCases {
		for _, a := range strings.Fields(c.owners + " " + c.siblings) {
			purls = append(purls, "pkg:maven/"+a+"@1.0")
		}
	}
	slices.Sort(purls)
	return slices.Compact(purls)
}

// javaUse returns a Java file that imports class and calls one method on it.
func javaUse(class string) string {
	simple := class[strings.LastIndexByte(class, '.')+1:]
	return fmt.Sprintf("import %s;\n\npublic class Main {\n    Object o = %s.of();\n}\n", class, simple)
}

func writeSources(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, code := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(code), 0o600); err != nil {
			t.Fatalf("write source: %v", err)
		}
	}
	return dir
}

// runDiet runs the service with the real source analyzer and returns the
// coupling of each dependency by PURL.
func runDiet(t *testing.T, analyzer SourceAnalyzer, dir string, purls []string, wheels map[string][]string) map[string]domaindiet.CouplingAnalysis {
	t.Helper()
	svc := NewService(
		&stubGraphAnalyzer{result: &domaindiet.GraphResult{DirectDeps: purls}},
		analyzer,
		&stubPyPIResolver{names: wheels},
		nil,
	)
	plan, err := svc.Run(context.Background(), DietInput{SourceRoot: dir})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	got := make(map[string]domaindiet.CouplingAnalysis)
	for _, e := range plan.Entries {
		got[e.PURL] = e.Coupling
	}
	return got
}

// TestMavenPackageTables_HaveOwnerExamples requires a class from the artifact's
// own jar for each row. An example of a sibling does not count: it shows only
// that the row can match a class of another jar.
func TestMavenPackageTables_HaveOwnerExamples(t *testing.T) {
	hasExample := make(map[string]bool)
	for _, c := range mavenCreditCases {
		for _, a := range strings.Fields(c.owners) {
			hasExample[strings.ToLower(a)] = true
		}
	}
	// TestRun_MavenSpringBootStarters covers these two: they are never the
	// longest match while the artifacts of mavenCreditCases are declared.
	hasExample["org.springframework.boot/spring-boot-starter"] = true
	hasExample["org.springframework.boot/spring-boot-starter-json"] = true

	for _, table := range []map[string][]string{mavenPackageOverrides, mavenJarPackages} {
		for key := range table {
			if !hasExample[key] {
				t.Errorf("%q has no case that names it in owners; add a class from its jar", key)
			}
		}
	}
}

func TestRun_MavenSpringBootStarters(t *testing.T) {
	analyzer := treesitter.NewAnalyzer()
	t.Cleanup(analyzer.Close)
	for purl, class := range map[string]string{
		"pkg:maven/org.springframework.boot/spring-boot-starter@3.3.0":      "org.springframework.boot.SpringApplication",
		"pkg:maven/org.springframework.boot/spring-boot-starter-json@3.3.0": "com.fasterxml.jackson.databind.ObjectMapper",
	} {
		dir := writeSources(t, map[string]string{"Main.java": javaUse(class)})
		if got := runDiet(t, analyzer, dir, []string{purl}, nil)[purl].ImportFileCount; got != 1 {
			t.Errorf("import %s: ImportFileCount of %s = %d, want 1", class, purl, got)
		}
	}
}

func TestRun_MavenJarPackages_CreditedArtifacts(t *testing.T) {
	purls := mavenCreditPURLs()
	analyzer := treesitter.NewAnalyzer()
	t.Cleanup(analyzer.Close)
	for _, c := range mavenCreditCases {
		t.Run(c.class, func(t *testing.T) {
			dir := writeSources(t, map[string]string{"Main.java": javaUse(c.class)})
			var got []string
			for purl, coupling := range runDiet(t, analyzer, dir, purls, nil) {
				if coupling.ImportFileCount > 0 {
					got = append(got, strings.TrimSuffix(strings.TrimPrefix(purl, "pkg:maven/"), "@1.0"))
				}
			}
			want := strings.Fields(c.owners + " " + c.siblings)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("import %s credits %v, want %v", c.class, got, want)
			}
		})
	}
}

// TestRun_MavenJarPackages_KeepOtherResults checks that a dependency credited by
// the shared analysis keeps exactly that result.
func TestRun_MavenJarPackages_KeepOtherResults(t *testing.T) {
	files := make(map[string]string)
	for i, c := range mavenCreditCases {
		files[fmt.Sprintf("Use%d.java", i)] = javaUse(c.class)
	}
	dir := writeSources(t, files)
	purls := mavenCreditPURLs()
	analyzer := treesitter.NewAnalyzer()
	t.Cleanup(analyzer.Close)

	before, err := analyzer.AnalyzeCoupling(context.Background(), dir, buildImportPaths(purls))
	if err != nil {
		t.Fatalf("AnalyzeCoupling() error: %v", err)
	}
	after := runDiet(t, analyzer, dir, purls, nil)
	if len(before) == 0 {
		t.Fatal("the shared analysis credited nothing")
	}
	for purl, want := range before {
		if !reflect.DeepEqual(after[purl], *want) {
			t.Errorf("%s = %+v, want %+v", purl, after[purl], *want)
		}
	}
}

func TestRun_MavenJarPackages_MixedProjects(t *testing.T) {
	const (
		gson        = "pkg:maven/com.google.code.gson/gson@2.10"
		scala       = "pkg:maven/org.scala-lang/scala-library@2.13.16"
		graphqlJava = "pkg:maven/com.graphql-java/graphql-java@21.5"
		jsr305      = "pkg:maven/com.google.code.findbugs/jsr305@3.0.2"
		lombok      = "pkg:maven/org.projectlombok/lombok@1.18.30"
	)
	type counts struct {
		imports, calls, breadth int
		wildcard, unused        bool
	}
	unused := counts{unused: true}
	tests := []struct {
		name   string
		purls  []string
		wheels map[string][]string
		files  map[string]string
		want   map[string]counts
	}{
		{
			name:  "Python package with a dotted name keeps its use",
			purls: []string{graphqlJava, "pkg:pypi/graphql.language@1.0"},
			files: map[string]string{
				"Main.java": "import graphql.GraphQL;\nclass Main { GraphQL api; }\n",
				"main.py":   "from graphql.language.ast import DocumentNode\nnode = DocumentNode()\n",
			},
			want: map[string]counts{
				graphqlJava:                     {imports: 1, calls: 1, breadth: 1},
				"pkg:pypi/graphql.language@1.0": {imports: 1, calls: 1, breadth: 1},
			},
		},
		{
			name:  "JavaScript import is not a use of the Java library",
			purls: []string{graphqlJava, "pkg:npm/graphql@16.8.1"},
			files: map[string]string{
				"Main.java": "class Main {}\n",
				"main.js":   "import { parse } from \"graphql\";\nparse(\"{ hello }\");\n",
			},
			want: map[string]counts{
				graphqlJava:              unused,
				"pkg:npm/graphql@16.8.1": {imports: 1, calls: 1, breadth: 1},
			},
		},
		{
			name:   "Python package resolved from its wheel keeps its result",
			purls:  []string{graphqlJava, "pkg:pypi/graphql-core@3.2.3"},
			wheels: map[string][]string{"graphql-core": {"graphql"}},
			files: map[string]string{
				"Main.java": "import graphql.Scalars;\nclass Main {\n    Object type = Scalars.GraphQLString;\n}\n",
				"main.py":   "from graphql import parse\nparse(\"{ hello }\")\n",
			},
			want: map[string]counts{
				graphqlJava: {imports: 1, calls: 1, breadth: 1},
				// The shared analysis also counts the Java import.
				"pkg:pypi/graphql-core@3.2.3": {imports: 2, calls: 2, breadth: 2},
			},
		},
		{
			name:  "wildcard import counts for a class listed by name",
			purls: []string{lombok, jsr305},
			files: map[string]string{
				"User.java": "import lombok.Data;\nimport javax.annotation.*;\n\n@Data\nclass User {\n    @Nullable String name;\n}\n",
			},
			want: map[string]counts{
				lombok: {imports: 1, calls: 1, breadth: 1},
				jsr305: {imports: 1, wildcard: true},
			},
		},
		{
			name:  "a table match alone leaves the others unjudged",
			purls: []string{lombok, "pkg:maven/com.example.app/helper@1.0", "pkg:maven/com.squareup.okhttp3/okhttp@4.12.0", "pkg:pypi/requests@2.32.0"},
			files: map[string]string{"Main.java": javaUse("lombok.Data")},
			want: map[string]counts{
				lombok:                                 {imports: 1, calls: 1, breadth: 1},
				"pkg:maven/com.example.app/helper@1.0": {},
				"pkg:maven/com.squareup.okhttp3/okhttp@4.12.0": {},
				"pkg:pypi/requests@2.32.0":                     {},
			},
		},
		{
			name:   "a namespace match and a table match are both added",
			purls:  []string{"pkg:pypi/protobuf@5.29.0", lombok, "pkg:maven/com.example.app/helper@1.0"},
			wheels: map[string][]string{"protobuf": {"google.protobuf"}},
			files: map[string]string{
				"Main.java": javaUse("lombok.Data"),
				"main.py":   "from google.protobuf.message import Message\nMessage()\n",
			},
			want: map[string]counts{
				"pkg:pypi/protobuf@5.29.0":             {imports: 1, calls: 1, breadth: 1},
				lombok:                                 {imports: 1, calls: 1, breadth: 1},
				"pkg:maven/com.example.app/helper@1.0": {},
			},
		},
		{
			name:  "with a match in the shared analysis the others are unused",
			purls: []string{lombok, "pkg:maven/com.example.app/helper@1.0", "pkg:maven/com.google.code.gson/gson@2.10"},
			files: map[string]string{"Main.java": javaUse("lombok.Data"), "Json.java": javaUse("com.google.gson.Gson")},
			want: map[string]counts{
				lombok:                                 {imports: 1, calls: 1, breadth: 1},
				"pkg:maven/com.example.app/helper@1.0": unused,
				"pkg:maven/com.google.code.gson/gson@2.10": {imports: 1, calls: 1, breadth: 1},
			},
		},
		{
			name:  "wildcard import of a one-word package",
			purls: []string{lombok, "pkg:maven/com.example.app/helper@1.0"},
			files: map[string]string{"User.java": "import lombok.*;\n\n@Data\nclass User { String name; }\n"},
			want: map[string]counts{
				lombok:                                 {imports: 1, wildcard: true},
				"pkg:maven/com.example.app/helper@1.0": {},
			},
		},
		{
			name: "wildcard import of a one-word package for a class listed by name",
			purls: []string{
				"pkg:maven/com.google.code.gson/gson@2.10",
				"pkg:maven/com.squareup.okhttp3/okhttp-urlconnection@4.12.0",
				"pkg:maven/com.squareup.okhttp3/logging-interceptor@4.12.0",
			},
			files: map[string]string{
				"Json.java": javaUse("com.google.gson.Gson"),
				"Main.java": "import okhttp3.*;\n\nclass Main { JavaNetCookieJar jar; }\n",
			},
			want: map[string]counts{
				"pkg:maven/com.google.code.gson/gson@2.10":                   {imports: 1, calls: 1, breadth: 1},
				"pkg:maven/com.squareup.okhttp3/okhttp-urlconnection@4.12.0": {imports: 1, wildcard: true},
				// It has only okhttp3.logging, which okhttp3.* does not import.
				"pkg:maven/com.squareup.okhttp3/logging-interceptor@4.12.0": unused,
			},
		},
		{
			name:  "longer groupId of another library wins",
			purls: []string{"pkg:maven/io.reactivex.rxjava2/rxjava@2.2.21", "pkg:maven/io.reactivex.rxjava3/rxjava@3.1.8"},
			files: map[string]string{"Main.java": javaUse("io.reactivex.rxjava3.core.Observable")},
			want: map[string]counts{
				"pkg:maven/io.reactivex.rxjava2/rxjava@2.2.21": unused,
				"pkg:maven/io.reactivex.rxjava3/rxjava@3.1.8":  {imports: 1, calls: 1, breadth: 1},
			},
		},
		{
			name:  "longer groupId wins whatever its case in the PURL",
			purls: []string{"pkg:maven/io.reactivex.rxjava2/rxjava@2.2.21", "pkg:maven/Io.ReactiveX.RxJava3/rxjava@3.1.8"},
			files: map[string]string{"Main.java": javaUse("io.reactivex.rxjava3.core.Observable")},
			want: map[string]counts{
				"pkg:maven/io.reactivex.rxjava2/rxjava@2.2.21": unused,
				"pkg:maven/Io.ReactiveX.RxJava3/rxjava@3.1.8":  {imports: 1, calls: 1, breadth: 1},
			},
		},
		{
			name:  "wildcard import of a one-word package known without the table",
			purls: []string{scala, gson},
			files: map[string]string{
				"Json.java": javaUse("com.google.gson.Gson"),
				"Main.java": "import scala.*;\n\nclass Main { Option<String> name; }\n",
			},
			want: map[string]counts{
				scala: {imports: 1, wildcard: true},
				gson:  {imports: 1, calls: 1, breadth: 1},
			},
		},
		{
			name:  "a one-word wildcard match alone leaves the others unjudged",
			purls: []string{scala, gson},
			files: map[string]string{"Main.java": "import scala.*;\n\nclass Main { Option<String> name; }\n"},
			want: map[string]counts{
				scala: {imports: 1, wildcard: true},
				gson:  {},
			},
		},
	}
	analyzer := treesitter.NewAnalyzer()
	t.Cleanup(analyzer.Close)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := make(map[string]counts)
			for purl, c := range runDiet(t, analyzer, writeSources(t, tt.files), tt.purls, tt.wheels) {
				got[purl] = counts{c.ImportFileCount, c.CallSiteCount, c.APIBreadth, c.HasWildcardImport, c.IsUnused}
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("coupling = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// TestAnalyzeCoupling_OneWordWildcardStaysUnmatched pins the shared analysis:
// if it matched these imports, a project where nothing matched before would get
// unused verdicts for its other dependencies.
func TestAnalyzeCoupling_OneWordWildcardStaysUnmatched(t *testing.T) {
	analyzer := treesitter.NewAnalyzer()
	t.Cleanup(analyzer.Close)
	for _, tt := range []struct{ name, source, purl string }{
		{"package name", "import junit.*;\n\nclass Main {}\n", "pkg:maven/junit/junit@4.13.2"},
		{"name spelled like the import", "import lombok.*;\n\nclass Main {}\n", "pkg:generic/lombok.%2A@1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeSources(t, map[string]string{"Main.java": tt.source})
			importPaths := buildImportPaths([]string{tt.purl})
			if len(importPaths) == 0 {
				t.Fatalf("no import paths for %s", tt.purl)
			}
			got, err := analyzer.AnalyzeCoupling(context.Background(), dir, importPaths)
			if err != nil {
				t.Fatalf("AnalyzeCoupling() error: %v", err)
			}
			if got != nil {
				t.Errorf("AnalyzeCoupling() = %v, want nil", got)
			}
		})
	}
}

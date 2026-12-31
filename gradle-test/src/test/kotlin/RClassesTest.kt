import java.io.ByteArrayOutputStream
import java.io.File
import java.util.jar.JarFile
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.gradle.testkit.runner.BuildResult
import org.gradle.testkit.runner.GradleRunner
import org.gradle.testkit.runner.TaskOutcome
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertNotEquals
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test
import org.junit.jupiter.params.ParameterizedTest
import org.junit.jupiter.params.provider.ValueSource

class RClassesTest : FixtureBuildTest() {

    private val outputDir by lazy { File(tempDir, "out") }

    private fun modules(): Map<String, JsonObject> =
        Json.parseToJsonElement(File(outputDir, "library-sources/modules.json").readText()).jsonObject
            .getValue("modules").jsonArray
            .associate { it.jsonObject.getValue("path").jsonPrimitive.content to it.jsonObject }

    private fun sourceSet(module: String, name: String): JsonObject = modules().getValue(module).getValue(name).jsonObject

    private fun JsonObject.namespace(): String = getValue("namespace").jsonPrimitive.content

    private fun JsonObject.folders(projectDir: File): List<String> =
        getValue("resourceFolders").jsonArray.map { File(it.jsonPrimitive.content).relativeTo(projectDir.canonicalFile).path }

    private fun JsonObject.extraNames(): List<String> =
        getValue("extraNames").jsonArray.map { it.jsonObject }
            .map { "${it.getValue("type").jsonPrimitive.content}/${it.getValue("name").jsonPrimitive.content}" }

    private fun libraryJar(): File {
        val folder = File(outputDir, "library-sources/r-classes")
        return File(folder, File(folder, "current.txt").readText())
    }

    private fun entryNames(jar: File): Set<String> = JarFile(jar).use { file -> file.entries().toList().map { it.name }.toSet() }

    private fun addToAndroidBlock(buildFile: File, text: String) = buildFile.appendText("\nandroid {\n$text\n}\n")

    @Test
    fun listsFoldersOfSelectedVariantByPriority() {
        val projectDir = copyFixture("android")

        runInitScript(projectDir, outputDir, environment = mapOf("LSP_ANDROID_VARIANT" to "prodRelease"))

        val main = sourceSet(":app", "main")
        assertEquals("com.example.app", main.namespace())
        assertEquals(
            listOf("prodRelease", "release", "prod", "main").map { "app/src/$it/res" },
            main.folders(projectDir),
        )
        assertEquals(setOf(":app", ":lib"), modules().keys)
        assertEquals(listOf("lib/src/release/res", "lib/src/main/res"), sourceSet(":lib", "main").folders(projectDir))
    }

    @Test
    fun listsFoldersOfAndroidTest() {
        val projectDir = copyFixture("android")
        addToAndroidBlock(File(projectDir, "lib/build.gradle.kts"), "testNamespace = \"com.example.custom\"")

        runInitScript(projectDir, outputDir)

        val appTest = sourceSet(":app", "androidTest")
        assertEquals("com.example.app.test", appTest.namespace())
        assertEquals(
            listOf("androidTestDemoDebug", "androidTestDebug", "androidTestDemo", "androidTest").map { "app/src/$it/res" },
            appTest.folders(projectDir),
        )
        assertEquals("com.example.custom", sourceSet(":lib", "androidTest").namespace())
    }

    @Test
    fun listsResValuesWithNoBuild() {
        val projectDir = copyFixture("resources")

        val result = runInitScript(projectDir, outputDir)

        assertEquals(listOf("string/from.res.value"), sourceSet(":app", "main").extraNames())
        assertEquals(listOf("string/from.res.value"), sourceSet(":app", "androidTest").extraNames())
        assertEquals(emptyList<String>(), sourceSet(":lib", "main").extraNames())
        assertFalse("resValues" in result.output, result.output)

        val buildFile = File(projectDir, "app/build.gradle.kts")
        buildFile.writeText(buildFile.readText().replace("from.res.value", "edited"))
        runInitScript(projectDir, outputDir)

        assertEquals(listOf("string/edited"), sourceSet(":app", "main").extraNames())
    }

    @Test
    fun keepsModuleWithResValueOfTask() {
        val projectDir = copyFixture("android")
        addToAndroidBlock(File(projectDir, "lib/build.gradle.kts"), "buildFeatures.resValues = true")
        File(projectDir, "lib/build.gradle.kts").appendText(
            """

            abstract class WriteValue : DefaultTask() {
                @get:OutputFile
                abstract val file: RegularFileProperty

                @TaskAction
                fun run() = file.get().asFile.writeText("value")
            }
            val writeValue = tasks.register<WriteValue>("writeValue") { file = layout.buildDirectory.file("value.txt") }
            androidComponents.onVariants { variant ->
                val value = writeValue.flatMap { it.file }.map { com.android.build.api.variant.ResValue(it.asFile.readText()) }
                variant.resValues.put(variant.makeResValueKey("string", "of_task"), value)
            }
            """.trimIndent()
        )

        runInitScript(projectDir, outputDir)

        assertEquals(listOf("lib/src/debug/res", "lib/src/main/res"), sourceSet(":lib", "main").folders(projectDir).take(2))
        assertTrue("androidx.annotation" in File(outputDir, "library-sources/workspace.json").readText())
    }

    @Test
    fun listsFoldersOfGeneratorTasksWithNoRunOfTasks() {
        val projectDir = copyFixture("android")
        File(projectDir, "lib/build.gradle.kts").appendText(
            """

            abstract class GenerateResources : DefaultTask() {
                @get:OutputDirectory
                abstract val folder: DirectoryProperty

                @TaskAction
                fun run() { error("the generator runs") }
            }
            val generate = tasks.register<GenerateResources>("generateResources")
            androidComponents.onVariants { it.sources.res?.addGeneratedSourceDirectory(generate, GenerateResources::folder) }
            """.trimIndent()
        )

        runInitScript(projectDir, outputDir)

        val folders = sourceSet(":lib", "main").folders(projectDir)
        assertEquals(listOf("lib/src/debug/res", "lib/src/main/res", "lib/build/generated/res/generateResources"), folders)
    }

    private fun addResourceFolders(projectDir: File) {
        for (folder in listOf("app/extra/res", "app/extraTest/res")) {
            File(projectDir, folder).mkdirs()
        }
        File(projectDir, "app/build.gradle.kts").appendText(
            """

            androidComponents.onVariants { variant ->
                variant.sources.res?.addStaticSourceDirectory("extra/res")
                variant.androidTest?.sources?.res?.addStaticSourceDirectory("extraTest/res")
            }
            """.trimIndent()
        )
    }

    @Test
    fun listsAddedFoldersFirst() {
        val projectDir = copyFixture("android")
        addResourceFolders(projectDir)

        runInitScript(projectDir, outputDir)

        assertEquals(
            listOf("extra", "src/demoDebug", "src/debug", "src/demo", "src/main").map { "app/$it/res" },
            sourceSet(":app", "main").folders(projectDir),
        )
        assertEquals("app/extraTest/res", sourceSet(":app", "androidTest").folders(projectDir).first())
    }

    private fun useAgp8(projectDir: File) {
        val rootBuild = File(projectDir, "build.gradle.kts")
        rootBuild.writeText(rootBuild.readText().replace("9.3.2", "8.13.0"))
        for (module in listOf("app", "lib")) {
            addToAndroidBlock(File(projectDir, "$module/build.gradle.kts"), "buildToolsVersion = \"36.0.0\"")
        }
    }

    /** AGP 8.13 fails with Gradle 9.6 or later. */
    private val agp8GradleVersion = "9.5.0"

    @Test
    fun listsAddedFoldersWithAgp8() {
        val projectDir = copyFixture("android")
        useAgp8(projectDir)
        addResourceFolders(projectDir)

        runInitScript(projectDir, outputDir, gradleVersion = agp8GradleVersion)

        assertEquals("app/extra/res", sourceSet(":app", "main").folders(projectDir).first())
        assertEquals("app/extraTest/res", sourceSet(":app", "androidTest").folders(projectDir).first())
    }

    @Test
    fun listsAddedFoldersOfModuleWithResValues() {
        val projectDir = copyFixture("resources")

        runInitScript(projectDir, outputDir)

        assertEquals("app/extra/res", sourceSet(":app", "main").folders(projectDir).first())
        assertEquals("app/extraTest/res", sourceSet(":app", "androidTest").folders(projectDir).first())
    }

    @Test
    fun listsModulesOfIncludedBuild() {
        val projectDir = copyFixture("android")
        copyFixture("resources", File(projectDir, "other"))
        File(projectDir, "settings.gradle.kts").appendText("\nincludeBuild(\"other\")\n")

        runInitScript(projectDir, outputDir)

        assertEquals(
            setOf(":app", ":lib", ":other:app", ":other:e2e", ":other:feature", ":other:lib"),
            modules().keys,
        )
    }

    @Test
    fun listsDynamicFeatureAndTestModules() {
        val projectDir = copyFixture("resources")

        runInitScript(projectDir, outputDir)

        val feature = sourceSet(":feature", "main")
        assertEquals("com.example.feature", feature.namespace())
        assertEquals(listOf("feature/src/debug/res", "feature/src/main/res"), feature.folders(projectDir))
        assertEquals("com.example.feature.test", sourceSet(":feature", "androidTest").namespace())
        val e2e = sourceSet(":e2e", "main")
        assertEquals("com.example.e2e", e2e.namespace())
        assertEquals(listOf("e2e/src/debug/res", "e2e/src/main/res"), e2e.folders(projectDir))
        assertFalse("androidTest" in modules().getValue(":e2e"))
    }

    @ParameterizedTest
    @ValueSource(strings = ["9.7.0", "9.9.4"])
    fun givesDynamicFeatureAndTestModulesToImport(gradleVersion: String) {
        val projectDir = copyFixture("resources")
        // Code of a build that runs after the init script must see no library.
        File(projectDir, "build.gradle.kts").appendText(
            """

            fun checkLibraries() = subprojects.filter { it.plugins.hasPlugin("com.android.library") }.forEach {
                it.extensions.getByType<com.android.build.api.dsl.LibraryExtension>()
            }
            gradle.projectsEvaluated { checkLibraries() }
            gradle.taskGraph.whenReady { checkLibraries() }
            """.trimIndent()
        )

        val result = runImport(projectDir, outputDir, gradleVersion = gradleVersion)

        assertEquals(
            listOf("library :e2e [debug]", "library :feature [debug, release]", "library :lib [debug, release]"),
            result.output.lines().filter { it.startsWith("library ") }.sorted(),
        )
        assertEquals("""{"problems":[]}""", File(outputDir, "problems.json").readText().filterNot { it.isWhitespace() })
    }

    @Test
    fun writesEmptyModuleListForJvmOnlyBuild() {
        runInitScript(copyFixture("jvm-only"), outputDir)

        assertEquals(emptySet<String>(), modules().keys)
    }

    @Test
    fun copiesOnlyRClassesOfLibraries() {
        val projectDir = copyFixture("android")

        runInitScript(projectDir, outputDir)

        val names = entryNames(libraryJar())
        assertTrue("androidx/core/R\$id.class" in names, names.toString())
        assertTrue(names.all { it.substringAfterLast('/').matches(Regex("""R(\$\w+)?\.class""")) }, names.toString())
    }

    private fun writeAar(aar: File, namespace: String, name: String) {
        ZipOutputStream(aar.outputStream()).use { zip ->
            val entries = mapOf(
                "AndroidManifest.xml" to "<manifest package=\"$namespace\"/>".toByteArray(),
                "R.txt" to "int string $name 0x0\n".toByteArray(),
                "classes.jar" to ByteArrayOutputStream().also { ZipOutputStream(it).close() }.toByteArray(),
            )
            for ((path, content) in entries) {
                zip.putNextEntry(ZipEntry(path))
                zip.write(content)
            }
        }
    }

    @Test
    fun copiesRClassesOfLocalLibraryAndKeepsJarPath() {
        val projectDir = copyFixture("android")
        writeAar(File(projectDir, "app/vendor.aar"), "com.vendor", "vendor_title")
        File(projectDir, "app/build.gradle.kts").appendText("\ndependencies {\n    implementation(files(\"vendor.aar\"))\n}\n")

        runInitScript(projectDir, outputDir)
        val firstJar = libraryJar()
        runInitScript(projectDir, outputDir)

        assertTrue("com/vendor/R\$string.class" in entryNames(libraryJar()))
        assertEquals(firstJar, libraryJar())
    }

    @Test
    fun givesLibraryJarNewPathForNewLibrary() {
        val projectDir = copyFixture("android")
        runInitScript(projectDir, outputDir)
        val oldJar = libraryJar()

        File(projectDir, "lib/build.gradle.kts").appendText("\ndependencies {\n    implementation(\"androidx.appcompat:appcompat:1.7.0\")\n}\n")
        runInitScript(projectDir, outputDir)

        assertNotEquals(oldJar, libraryJar())
        assertTrue(oldJar.isFile)
        assertTrue("androidx/appcompat/R\$attr.class" in entryNames(libraryJar()))
    }

    @Test
    fun writesDeletedLibraryJarAgain() {
        val projectDir = copyFixture("android")
        runInitScript(projectDir, outputDir)
        val jar = libraryJar()
        jar.delete()

        runInitScript(projectDir, outputDir)

        assertTrue(jar.isFile)
        assertEquals(jar, libraryJar())
    }

    /** Reads the same values as the import of kotlin-lsp. */
    private fun writeImportProbe(output: File): File {
        val probe = File(tempDir, "probe.gradle")
        probe.writeText(
            """
            gradle.allprojects { project ->
                if (project.path != ':lib') { return }
                project.tasks.register('importProbe') { task ->
                    def classpaths = ['debugCompileClasspath', 'debugUnitTestCompileClasspath', 'debugAndroidTestCompileClasspath'].collectEntries { name ->
                        [(name): project.configurations.getByName(name).incoming.artifactView { view ->
                            view.lenient(true)
                            view.attributes { it.attribute(Attribute.of('artifactType', String), 'jar') }
                            view.componentFilter { !(it instanceof org.gradle.api.artifacts.component.ProjectComponentIdentifier) }
                        }.files]
                    }
                    def taskType = project.extensions.getByName('androidComponents').class.classLoader
                        .loadClass('com.android.build.gradle.internal.res.GenerateLibraryRFileTask')
                    def rClassJar = project.tasks.withType(taskType).find { it.variantName == 'debug' }.getRClassOutputJar().asFile.orNull
                    task.doLast {
                        def lines = classpaths.collectMany { name, files ->
                            files.findAll { it.path.contains('/r-classes/') }.collect { "${'$'}name\t${'$'}it" }
                        }
                        lines << "R jar\t${'$'}rClassJar"
                        new File('${output.absolutePath}').text = lines.join('\n')
                    }
                }
            }
            """.trimIndent()
        )
        return probe
    }

    @Test
    fun givesImportLibraryJarInPlaceOfModuleJar() {
        val projectDir = copyFixture("android")
        runInitScript(projectDir, outputDir)
        runNormalBuild(projectDir, ":lib:generateDebugRFile")
        val output = File(tempDir, "import.txt")

        runInitScript(projectDir, outputDir, listOf("-I", writeImportProbe(output).absolutePath, ":lib:importProbe"))

        assertEquals(
            listOf(
                "debugUnitTestCompileClasspath\t${libraryJar()}",
                "debugAndroidTestCompileClasspath\t${libraryJar()}",
                "R jar\t${libraryJar()}",
            ),
            output.readLines(),
        )
    }

    private fun runNormalBuild(projectDir: File, vararg arguments: String, gradleVersion: String = this.gradleVersion): BuildResult =
        GradleRunner.create()
            .withProjectDir(projectDir)
            .withTestKitDir(testKitDir)
            .withGradleVersion(gradleVersion)
            .withEnvironment(System.getenv() - "ANDROID_SDK_ROOT" + ("ANDROID_HOME" to androidHome))
            .withArguments(*arguments)
            .build()

    /** With KSP or kapt, the import compiles the modules. */
    private fun addAnnotationProcessors(projectDir: File, kaptPlugin: String) {
        addPlugins(File(projectDir, "lib"), "id(\"com.google.devtools.ksp\") version \"2.3.4\"")
        addPlugins(File(projectDir, "app"), kaptPlugin)
        val processors = mapOf(
            "lib" to "\"ksp\"(\"com.squareup.moshi:moshi-kotlin-codegen:1.15.2\")",
            "app" to "\"kapt\"(\"com.google.auto.service:auto-service:1.1.1\")",
        )
        for ((module, processor) in processors) {
            File(projectDir, "$module/build.gradle.kts").appendText("\ndependencies {\n    $processor\n}\n")
        }
    }

    /** Adds code that uses `R`, and the `R.java` of the editor. */
    private fun addSources(projectDir: File, module: String, namespace: String) {
        addToAndroidBlock(File(projectDir, "$module/build.gradle.kts"), "buildFeatures.buildConfig = true")
        val folder = File(projectDir, "$module/src/main/kotlin").apply { mkdirs() }
        File(folder, "Use.kt").writeText("package $namespace\n\nfun use() = R::class.java\n")
        val javaFolder = File(projectDir, "$module/src/main/java/${namespace.replace('.', '/')}").apply { mkdirs() }
        File(javaFolder, "JavaUse.java").writeText("package $namespace;\n\nclass JavaUse {\n    Class<?> use = R.class;\n}\n")
        File(outputDir, "r-src/~$module/main/${namespace.replace('.', '/')}/R.java")
            .apply { parentFile.mkdirs() }
            .writeText("package $namespace;\n\npublic final class R {\n}\n")
    }

    private fun assertImportKeepsInputs(projectDir: File, gradleVersion: String = this.gradleVersion) {
        for ((module, namespace) in mapOf("lib" to "com.example.lib", "app" to "com.example.app")) {
            addSources(projectDir, module, namespace)
        }
        val tasks = arrayOf(":app:compileDemoDebugJavaWithJavac", ":lib:bundleLibCompileToJarDebug", ":lib:generateDebugRFile")
        val executed = runNormalBuild(projectDir, *tasks, gradleVersion = gradleVersion).tasks(TaskOutcome.SUCCESS).map { it.path }

        val importRun = runInitScript(projectDir, outputDir, tasks.toList(), gradleVersion = gradleVersion)
        val nextBuild = runNormalBuild(projectDir, *tasks, gradleVersion = gradleVersion)

        assertTrue(executed.containsAll(listOf(":lib:kspDebugKotlin", ":app:kaptDemoDebugKotlin", ":app:compileDemoDebugKotlin")), executed.toString())
        assertFalse("kotlin-lsp-android: cannot" in importRun.output, importRun.output)
        assertUpToDate(executed, importRun, nextBuild)
    }

    private fun assertUpToDate(tasks: List<String>, vararg results: BuildResult) {
        for (result in results) {
            assertEquals(emptyList<String>(), tasks - result.tasks(TaskOutcome.UP_TO_DATE).map { it.path }.toSet())
        }
    }

    @Test
    fun keepsInputsOfTasksThatImportRuns() {
        val projectDir = copyFixture("android")
        addAnnotationProcessors(projectDir, "id(\"com.android.legacy-kapt\") version \"9.3.2\"")

        assertImportKeepsInputs(projectDir)
    }

    private fun assertImportKeepsInputsOfSkippedModules(kspModule: String, kaptModule: String) {
        val projectDir = copyFixture("resources")
        val modules = listOf(kspModule, kaptModule)
        addAnnotationProcessorsToSkippedModules(projectDir, kspModule, kaptModule)
        modules.forEach { addSources(projectDir, it, "com.example.$it") }
        val tasks = modules.map { ":$it:compileDebugJavaWithJavac" }
        val executed = runNormalBuild(projectDir, *tasks.toTypedArray()).tasks(TaskOutcome.SUCCESS).map { it.path }

        val importRun = runImport(projectDir, outputDir, tasks)
        val nextBuild = runNormalBuild(projectDir, *tasks.toTypedArray())

        val expected = listOf(":$kspModule:kspDebugKotlin", ":$kaptModule:kaptDebugKotlin", ":$kspModule:compileDebugKotlin")
        assertTrue(executed.containsAll(expected), executed.toString())
        assertTrue(modules.all { "library :$it" in importRun.output }, importRun.output)
        assertFalse("kotlin-lsp-android: cannot" in importRun.output, importRun.output)
        assertUpToDate(executed, importRun, nextBuild)
    }

    @Test
    fun keepsInputsOfDynamicFeatureWithKspAndTestModuleWithKapt() {
        assertImportKeepsInputsOfSkippedModules(kspModule = "feature", kaptModule = "e2e")
    }

    @Test
    fun keepsInputsOfDynamicFeatureWithKaptAndTestModuleWithKsp() {
        assertImportKeepsInputsOfSkippedModules(kspModule = "e2e", kaptModule = "feature")
    }

    @Test
    fun keepsInputsOfTasksThatImportRunsWithAgp8() {
        val projectDir = copyFixture("android")
        useAgp8(projectDir)
        addPlugins(projectDir, "kotlin(\"android\") version \"2.3.0\" apply false")
        for (module in listOf("app", "lib")) {
            addPlugins(File(projectDir, module), "kotlin(\"android\")")
            addToAndroidBlock(File(projectDir, "$module/build.gradle.kts"), "kotlin.jvmToolchain(17)")
        }
        addAnnotationProcessors(projectDir, "kotlin(\"kapt\")")

        assertImportKeepsInputs(projectDir, gradleVersion = agp8GradleVersion)
    }
}

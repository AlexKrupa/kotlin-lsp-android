import java.io.File
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.jupiter.api.Assertions.assertEquals
import org.junit.jupiter.api.Assertions.assertFalse
import org.junit.jupiter.api.Assertions.assertTrue
import org.junit.jupiter.api.Test

class InternalApisTest : FixtureBuildTest() {

    private val outputDir by lazy { File(tempDir, "out") }
    private val problemsFile by lazy { File(outputDir, "problems.json") }

    private fun problems(): List<Map<String, String>> =
        Json.parseToJsonElement(problemsFile.readText()).jsonObject.getValue("problems").jsonArray
            .map { problem -> problem.jsonObject.mapValues { it.value.jsonPrimitive.content } }

    /** The init script after an update that removed the API. */
    private fun scriptWithoutApi(name: String): File = changedScript(name, "removedApi")

    private fun changedScript(old: String, new: String): File {
        val text = initScript.readText()
        require(old in text) { "the init script does not use $old" }
        return File(tempDir, "broken.gradle").apply { writeText(text.replace(old, new)) }
    }

    @Test
    fun writesNoProblemWithKnownVersions() {
        val projectDir = copyFixture("android")

        runInitScript(projectDir, outputDir, listOf(":lib:compileDebugKotlin"))

        assertEquals(emptyList<Map<String, String>>(), problems())
    }

    @Test
    fun keepsProblemUntilFix() {
        val projectDir = copyFixture("android")
        val script = scriptWithoutApi("getRClassOutputJar")
        val expected = listOf("GenerateLibraryRFileTask", "LinkApplicationAndroidResourcesTask").map {
            mapOf(
                "product" to "AGP 9.3.2",
                "lost" to "R names of libraries, and new R names of other modules",
                "api" to "$it.removedApi",
                "error" to "NoSuchMethodException",
            )
        }

        runInitScript(projectDir, outputDir, script = script)
        assertEquals(expected.toSet(), problems().toSet())
        // The first run writes files that are inputs of the configuration.
        runInitScript(projectDir, outputDir, script = script)
        problemsFile.delete()
        val cachedRun = runInitScript(projectDir, outputDir, script = script)
        assertTrue("Reusing configuration cache" in cachedRun.output, cachedRun.output)
        assertEquals(expected.toSet(), problems().toSet())
        runInitScript(projectDir, outputDir)

        assertEquals(emptyList<Map<String, String>>(), problems())
    }

    @Test
    fun keepsOtherResourceFoldersWithoutApiOfAddedFolders() {
        val projectDir = copyFixture("resources")

        runInitScript(projectDir, outputDir, script = scriptWithoutApi("getVariantSourcesWithFilter"))

        assertEquals(
            listOf(
                mapOf(
                    "product" to "AGP 9.3.2",
                    "lost" to "R names from folders of addStaticSourceDirectory",
                    "api" to "LayeredSourceDirectoriesImpl.removedApi",
                    "error" to "MissingMethodException",
                )
            ),
            problems(),
        )
        val modules = File(outputDir, "library-sources/modules.json").readText()
        assertTrue("app/src/main/res" in modules, modules)
        assertFalse("app/extra/res" in modules, modules)
    }

    @Test
    fun writesProblemOfResultWithNoSourceLayers() {
        val projectDir = copyFixture("resources")
        val call = ".asType(filterType))"

        runInitScript(projectDir, outputDir, script = changedScript(call, "$call.findAll { false }"))

        assertEquals("The result has no source layers", problems().single()["error"])
    }

    @Test
    fun writesProblemOfModulesAndBuildsOnce() {
        val projectDir = copyFixture("android")
        copyFixture("resources", File(projectDir, "other"))
        File(projectDir, "settings.gradle.kts").appendText("\nincludeBuild(\"other\")\n")

        runInitScript(projectDir, outputDir, script = scriptWithoutApi("getRClassOutputJar"))

        assertEquals(2, problems().size, problems().toString())
    }

    @Test
    fun removesProblemOfRemovedIncludedBuild() {
        val projectDir = copyFixture("jvm-only")
        copyFixture("android", File(projectDir, "other"))
        val settings = File(projectDir, "settings.gradle.kts")
        val oldSettings = settings.readText()
        settings.appendText("\nincludeBuild(\"other\")\n")
        runInitScript(projectDir, outputDir, script = scriptWithoutApi("getRClassOutputJar"))
        assertEquals(2, problems().size, problems().toString())
        settings.writeText(oldSettings)

        runInitScript(projectDir, outputDir)

        assertEquals(emptyList<Map<String, String>>(), problems())
    }

    @Test
    fun writesProblemOfRenamedTaskProperty() {
        val projectDir = copyFixture("android")

        runInitScript(projectDir, outputDir, listOf(":lib:compileDebugKotlin"), script = scriptWithoutApi("javaSources"))

        val problem = problems().single()
        assertTrue(problem.getValue("product").matches(Regex("""Kotlin \d+\.\d+\.\d+""")), problem.toString())
        assertEquals("KotlinCompile.removedApi", problem["api"])
        assertEquals("MissingPropertyException", problem["error"])
    }

    @Test
    fun writesProblemOfEachRenamedPropertyOfKspAndKapt() {
        val projectDir = copyFixture("resources")
        addAnnotationProcessorsToSkippedModules(projectDir, kspModule = "feature", kaptModule = "e2e")
        // The comma is only in the list of the checked properties.
        val script = File(tempDir, "broken.gradle").apply {
            writeText(initScript.readText().replace(Regex("(javaSourceRoots|'additionalSources|'source)',"), "$1Old',"))
        }

        runImport(projectDir, outputDir, listOf(":feature:kspDebugKotlin", ":e2e:kaptDebugKotlin"), script)

        assertEquals(
            setOf("KspAATask.kspConfig.javaSourceRootsOld", "KaptGenerateStubsTask.additionalSourcesOld", "KaptTask.sourceOld"),
            problems().map { it["api"] }.toSet(),
        )
    }

    @Test
    fun writesProblemOfImportPlugin() {
        val projectDir = copyFixture("resources")

        val result = runImport(projectDir, outputDir, script = scriptWithoutApi("access\$collectAndroidVariants"))

        assertFalse("library :feature" in result.output, result.output)
        assertEquals(
            listOf(
                mapOf(
                    "product" to "kotlin-lsp",
                    "lost" to "all code features in dynamic feature and test modules",
                    "api" to "AndroidVariants.collectAndroidVariants",
                    "error" to "NoSuchMethodException",
                )
            ),
            problems(),
        )
    }

    @Test
    fun writesProblemOfVariantsOfImportPlugin() {
        val projectDir = copyFixture("resources")

        runImport(projectDir, outputDir, script = changedScript("it.getMethod('getAndroidVariants'", "it.getMethod('removedApi'"))

        assertEquals("AndroidVariants.getAndroidVariants", problems().single()["api"])
    }

    @Test
    fun writesProblemOfPluginManager() {
        val projectDir = copyFixture("resources")

        val result = runImport(projectDir, outputDir, script = scriptWithoutApi("idMappings"))

        assertFalse("library :feature" in result.output, result.output)
        assertEquals("Gradle 9.7.0", problems().single()["product"])
        assertEquals("NoSuchFieldException", problems().single()["error"])
    }

    @Test
    fun writesProblemOfPluginIdWithNoEffect() {
        val projectDir = copyFixture("resources")

        runImport(projectDir, outputDir, script = changedScript("mappings.put(", "new HashMap(mappings).put("))

        assertEquals("The plugin ID has no effect", problems().single()["error"])
    }

    @Test
    fun writesMissingImportPluginOnlyInImport() {
        val projectDir = copyFixture("resources")
        File(projectDir, "build.gradle.kts").appendText("\ntasks.register(\"prepareKotlinIdeaImport\")\n")

        runInitScript(projectDir, outputDir)
        assertEquals(emptyList<Map<String, String>>(), problems())
        runInitScript(projectDir, outputDir, tasks = listOf("prepareKotlinIdeaImport"))

        assertEquals("The import plugin is missing", problems().single()["error"])
    }

    @Test
    fun marksImportOfOldGradleWithNoProblem() {
        val projectDir = copyFixture("jvm-only")
        outputDir.mkdirs()
        problemsFile.writeText("""{"problems": [{"product": "AGP 9.6.0"}]}""")

        runInitScript(projectDir, outputDir, gradleVersion = "8.14.3", tasks = emptyList())

        assertTrue(File(outputDir, "last-import").isFile)
        assertEquals(emptyList<Map<String, String>>(), problems())
    }
}
